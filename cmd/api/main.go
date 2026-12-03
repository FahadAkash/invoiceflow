package main

import (
	"context"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/hibiken/asynq"
	"github.com/redis/go-redis/v9"

	"invoiceflow/internal/api"
	"invoiceflow/internal/config"
	"invoiceflow/internal/ingest"
	"invoiceflow/internal/iq"
	"invoiceflow/internal/lhdn"
	"invoiceflow/internal/obs"
	"invoiceflow/internal/queue"
	"invoiceflow/internal/rules"
	"invoiceflow/internal/store/objectstore"
	"invoiceflow/internal/store/postgres"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	cfg := config.Load()
	log := obs.NewLogger("api", os.Stdout)
	metrics := obs.NewMetrics(nil)
	shutdownTracer, err := obs.InitTracer(ctx, "invoiceflow-api", cfg.OTLPEndpoint)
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
	ins := asynq.NewInspector(asynq.RedisClientOpt{Addr: cfg.RedisAddr})
	defer ins.Close()

	rdb := redis.NewClient(&redis.Options{Addr: cfg.RedisAddr})
	defer rdb.Close()

	lhdnCli := lhdn.NewHTTPClient(cfg.LHDNBaseURL, cfg.LHDNClientID, cfg.LHDNClientSecret, metrics)
	tokSrc := lhdn.NewTokenSource(lhdnCli, rdb, cfg.TokenRefreshSkew)
	cb := lhdn.NewCircuitBreaker(lhdn.BreakerConfig{
		ConsecutiveFailures: cfg.CircuitConsecutiveFailure,
		FailureRate:         cfg.CircuitFailureRate,
		Window:              cfg.CircuitWindow,
		OpenMin:             cfg.CircuitOpenMin,
		OpenMax:             cfg.CircuitOpenMax,
	}, metrics)

	var llm iq.LLM = iq.NewMockProvider(cfg.AIModel)
	switch cfg.AIProvider {
	case "openai":
		llm = iq.NewOpenAICompatibleProvider(cfg.AIBaseURL, cfg.AIAPIKey, cfg.AIModel, cfg.AITimeout)
	case "gemini":
		llm = iq.NewGeminiProvider(cfg.AIAPIKey, cfg.AIModel, cfg.AITimeout)
	}

	ingSvc := &ingest.Service{Repo: pg, Objects: objs, Queue: q, Metrics: metrics, MaxBatch: cfg.IngestMaxBatch}
	ruleH := &rules.Handler{Repo: pg, Engine: rules.NewEngine(), Queue: q, Metrics: metrics}
	iqSvc := iq.NewService(pg, objs, llm, cfg.AIModel, cfg.AIDailyTokenBudget, cfg.AIMaxOutputTokens, metrics)

	e := api.NewServer(api.Deps{
		Cfg: cfg, Repo: pg, Objects: objs, Queue: q, Ingest: ingSvc,
		Rules: ruleH, LHDN: lhdnCli, AuthSrc: tokSrc, Circuit: cb,
		IQ: iqSvc, Metrics: metrics, AsynqIns: ins,
	})

	go func() {
		log.Info("api listening", "addr", cfg.HTTPAddr)
		if err := e.Start(cfg.HTTPAddr); err != nil && err != http.ErrServerClosed {
			log.Error("api server error", "err", err)
			cancel()
		}
	}()

	<-ctx.Done()
	shutCtx, shutCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutCancel()
	_ = e.Shutdown(shutCtx)
}
