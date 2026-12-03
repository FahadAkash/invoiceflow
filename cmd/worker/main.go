package main

import (
	"context"
	"os"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"github.com/hibiken/asynq"
	"github.com/redis/go-redis/v9"

	"invoiceflow/internal/config"
	"invoiceflow/internal/iq"
	"invoiceflow/internal/lhdn"
	"invoiceflow/internal/notify"
	"invoiceflow/internal/obs"
	"invoiceflow/internal/pdf"
	"invoiceflow/internal/poll"
	"invoiceflow/internal/queue"
	"invoiceflow/internal/rules"
	"invoiceflow/internal/store/objectstore"
	"invoiceflow/internal/store/postgres"
	"invoiceflow/internal/submit"
	"invoiceflow/internal/transform"
	"invoiceflow/internal/ubl"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	cfg := config.Load()
	log := obs.NewLogger("worker", os.Stdout)
	metrics := obs.NewMetrics(nil)
	shutdownTracer, err := obs.InitTracer(ctx, "invoiceflow-worker", cfg.OTLPEndpoint)
	if err == nil && shutdownTracer != nil {
		defer func() { _ = shutdownTracer(context.Background()) }()
	}

	pg, err := postgres.NewStore(ctx, cfg.PostgresDSN)
	if err != nil {
		log.Error("postgres connect failed", "err", err)
		os.Exit(1)
	}
	defer pg.Close()

	objs, err := objectstore.NewMinIOStore(ctx, cfg.MinIOEndpoint, cfg.MinIOAccessKey, cfg.MinIOSecretKey, cfg.MinIOBucket, cfg.MinIOUseSSL)
	if err != nil {
		log.Error("minio connect failed", "err", err)
		os.Exit(1)
	}

	q := queue.NewClient(cfg.RedisAddr)
	defer q.Close()
	rdb := redis.NewClient(&redis.Options{Addr: cfg.RedisAddr})
	defer rdb.Close()

	mapper, err := transform.NewDefaultMapper()
	if err != nil {
		log.Error("mapper init failed", "err", err)
		os.Exit(1)
	}
	ruleH := &rules.Handler{Repo: pg, Engine: rules.NewEngine(), Queue: q, Metrics: metrics}
	transH := &transform.Handler{Repo: pg, Objects: objs, Mapper: mapper, Queue: q, Metrics: metrics}
	ublH := &ubl.Handler{Repo: pg, Objects: objs, Metrics: metrics}

	lhdnCli := lhdn.NewHTTPClient(cfg.LHDNBaseURL, cfg.LHDNClientID, cfg.LHDNClientSecret, metrics)
	tokSrc := lhdn.NewTokenSource(lhdnCli, rdb, cfg.TokenRefreshSkew)
	limiter := lhdn.NewRateLimiter(rdb, cfg.SubmitRatePerMin, metrics)
	cb := lhdn.NewCircuitBreaker(lhdn.BreakerConfig{
		ConsecutiveFailures: cfg.CircuitConsecutiveFailure,
		FailureRate:         cfg.CircuitFailureRate,
		Window:              cfg.CircuitWindow,
		OpenMin:             cfg.CircuitOpenMin,
		OpenMax:             cfg.CircuitOpenMax,
	}, metrics)

	subH := &submit.Handler{
		Repo: pg, Objects: objs, LHDN: lhdnCli, Circuit: cb, Limiter: limiter, Auth: tokSrc,
		Queue: q, Rules: ruleH, Metrics: metrics, Logger: log, SafetyWindow: cfg.ReconcileSafetyWindow,
	}
	pollH := &poll.Handler{
		Repo: pg, LHDN: lhdnCli, Auth: tokSrc, Queue: q, Metrics: metrics, Logger: log,
		AIEnabled: cfg.AIEnabled, InitialDelay: cfg.PollInitialDelay, PollCap: cfg.PollCap, MaxAge: cfg.PollMaxAge,
	}
	pdfH := &pdf.Handler{Repo: pg, Objects: objs}
	notifyH := notify.NewRelay(pg, cfg.WebhookSecret, cfg.WebhookRetryWindow, metrics)
	iqH := iq.NewService(pg, objs, iq.NewMockProvider(cfg.AIModel), cfg.AIModel, cfg.AIDailyTokenBudget, cfg.AIMaxOutputTokens, metrics)

	queues := parseQueues(os.Getenv("WORKER_QUEUES"))
	concurrency := 20
	if len(queues) == 1 && queues["pdf"] > 0 {
		concurrency = runtime.NumCPU() // Dedicated PDF worker pool (Section 11.5)
	}

	srv := queue.NewServer(cfg.RedisAddr, concurrency, queues)
	mux := asynq.NewServeMux()
	mux.HandleFunc(queue.TypeTransform, transH.ProcessTask)
	mux.HandleFunc(queue.TypeValidate, ruleH.ProcessTask)
	mux.HandleFunc(queue.TypeBuild, ublH.ProcessTask)
	mux.HandleFunc(queue.TypeSubmit, subH.ProcessTask)
	mux.HandleFunc(queue.TypeReconcile, subH.ProcessReconcileTask)
	mux.HandleFunc(queue.TypePoll, pollH.ProcessTask)
	mux.HandleFunc(queue.TypePDF, pdfH.ProcessTask)
	mux.HandleFunc(queue.TypeNotify, notifyH.ProcessTask)
	mux.HandleFunc(queue.TypeInvestigate, iqH.ProcessTask)

	go func() {
		<-ctx.Done()
		srv.Shutdown() // Graceful SIGTERM drain
	}()

	log.Info("worker starting", "queues", queues, "concurrency", concurrency)
	if err := srv.Run(mux); err != nil {
		log.Error("worker stopped", "err", err)
		os.Exit(1)
	}
}

func parseQueues(spec string) map[string]int {
	if strings.TrimSpace(spec) == "" {
		return queue.Weights
	}
	out := make(map[string]int)
	for _, part := range strings.Split(spec, ",") {
		kv := strings.SplitN(strings.TrimSpace(part), ":", 2)
		if len(kv) == 2 {
			if w, err := strconv.Atoi(kv[1]); err == nil && w > 0 {
				out[kv[0]] = w
			}
		}
	}
	if len(out) == 0 {
		return queue.Weights
	}
	return out
}
