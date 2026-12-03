package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"

	"invoiceflow/internal/config"
	"invoiceflow/internal/ingest"
	"invoiceflow/internal/notify"
	"invoiceflow/internal/obs"
	"invoiceflow/internal/queue"
	"invoiceflow/internal/reconcile"
	"invoiceflow/internal/store/objectstore"
	"invoiceflow/internal/store/postgres"
	"invoiceflow/internal/submit"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	cfg := config.Load()
	log := obs.NewLogger("scheduler", os.Stdout)
	metrics := obs.NewMetrics(nil)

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

	batcher := &submit.Batcher{Repo: pg, Queue: q, Redis: rdb, MaxDocs: cfg.BatchMaxDocs, MaxBytes: cfg.BatchMaxBytes}
	sweeper := &reconcile.Sweeper{Repo: pg, Queue: q, Metrics: metrics, Logger: log, StuckThreshold: cfg.StuckThreshold, SendingTimeout: cfg.SendingTimeout}
	relay := notify.NewRelay(pg, cfg.WebhookSecret, cfg.WebhookRetryWindow, metrics)
	ingSvc := &ingest.Service{Repo: pg, Objects: objs, Queue: q, Metrics: metrics, MaxBatch: cfg.IngestMaxBatch}

	batchTick := time.NewTicker(cfg.BatchMaxWait)
	sweepTick := time.NewTicker(time.Minute)
	outboxTick := time.NewTicker(5 * time.Second)
	nightlyTick := time.NewTicker(24 * time.Hour)
	defer batchTick.Stop()
	defer sweepTick.Stop()
	defer outboxTick.Stop()
	defer nightlyTick.Stop()

	log.Info("scheduler started", "batchWait", cfg.BatchMaxWait.String())

	for {
		select {
		case <-ctx.Done():
			log.Info("scheduler shutting down")
			return
		case <-batchTick.C:
			ents, err := pg.ListActiveEntities(ctx)
			if err != nil {
				continue
			}
			for _, ent := range ents {
				_, _ = batcher.RunEntity(ctx, ent.ID)
				_, _ = ingSvc.ProcessDropDirectory(ctx, cfg.FileDropDir, ent.ID, "SAP_FILEDROP")
			}
		case <-sweepTick.C:
			_, _ = sweeper.RunOnce(ctx)
		case <-outboxTick.C:
			_, _ = relay.FlushDue(ctx, 50)
		case <-nightlyTick.C:
			_ = sweeper.RunNightlyAuditCheckpoint(ctx)
		}
	}
}
