package reconcile

import (
	"context"
	"log/slog"
	"time"

	"invoiceflow/internal/domain"
	"invoiceflow/internal/obs"
	"invoiceflow/internal/queue"
	"invoiceflow/internal/store"
)

type SweepStats struct {
	TransformRequeued  int
	ValidateRequeued   int
	BuildRequeued      int
	SendingMarkedUnk   int
	PollRequeued       int
	PDFRequeued        int
	ReadySLAAlerted    int
	OutboxOverdueCount int
}

// Sweeper implements Section 10.5.12 recovery sweeps so Redis loss or crashed workers never lose an invoice.
type Sweeper struct {
	Repo           store.Repository
	Queue          queue.Enqueuer
	Metrics        *obs.Metrics
	Logger         *slog.Logger
	StuckThreshold time.Duration
	SendingTimeout time.Duration
	PDFStuckAge    time.Duration
}

func (s *Sweeper) RunOnce(ctx context.Context) (SweepStats, error) {
	var stats SweepStats
	stuck := s.StuckThreshold
	if stuck <= 0 {
		stuck = 2 * time.Minute
	}
	sendingTO := s.SendingTimeout
	if sendingTO <= 0 {
		sendingTO = 2 * time.Minute
	}
	pdfAge := s.PDFStuckAge
	if pdfAge <= 0 {
		pdfAge = 5 * time.Minute
	}

	if list, err := s.Repo.FindStuckInvoices(ctx, domain.StatusReceived, stuck); err == nil {
		for _, inv := range list {
			_ = s.Queue.EnqueueInvoice(ctx, queue.TypeTransform, "core", inv.ID)
			stats.TransformRequeued++
		}
	}
	if list, err := s.Repo.FindStuckInvoices(ctx, domain.StatusTransformed, stuck); err == nil {
		for _, inv := range list {
			_ = s.Queue.EnqueueInvoice(ctx, queue.TypeValidate, "core", inv.ID)
			stats.ValidateRequeued++
		}
	}
	if list, err := s.Repo.FindStuckInvoices(ctx, domain.StatusValidated, stuck); err == nil {
		for _, inv := range list {
			_ = s.Queue.EnqueueInvoice(ctx, queue.TypeBuild, "core", inv.ID)
			stats.BuildRequeued++
		}
	}
	if list, err := s.Repo.FindStuckInvoices(ctx, domain.StatusReadyToSubmit, 10*time.Minute); err == nil && len(list) > 0 {
		stats.ReadySLAAlerted = len(list)
		if s.Logger != nil {
			s.Logger.Warn("READY_TO_SUBMIT backlog SLA alert", "count", len(list))
		}
	}
	if subs, err := s.Repo.FindStaleSendingSubmissions(ctx, sendingTO); err == nil {
		for _, sub := range subs {
			_ = s.Repo.MarkSubmissionUnknown(ctx, sub.ID, "stale SENDING timeout")
			_ = s.Queue.EnqueueSubmission(ctx, queue.TypeReconcile, "reconcile", sub.ID)
			stats.SendingMarkedUnk++
		}
	}
	if list, err := s.Repo.FindStuckInvoices(ctx, domain.StatusSubmitted, stuck); err == nil {
		seenSub := make(map[string]bool)
		for _, inv := range list {
			if inv.SubmissionID != "" && !seenSub[inv.SubmissionID] && !s.Queue.HasPendingTask(queue.TypePoll, inv.SubmissionID) {
				seenSub[inv.SubmissionID] = true
				_ = s.Queue.EnqueueSubmission(ctx, queue.TypePoll, "poll", inv.SubmissionID)
				stats.PollRequeued++
			}
		}
	}
	if list, err := s.Repo.FindPendingPDFInvoices(ctx, pdfAge); err == nil {
		for _, inv := range list {
			_ = s.Queue.EnqueueInvoice(ctx, queue.TypePDF, "pdf", inv.ID)
			stats.PDFRequeued++
		}
	}
	if due, err := s.Repo.FetchDueOutbox(ctx, time.Now().UTC(), 100); err == nil {
		cutoff := time.Now().UTC().Add(-10 * time.Minute)
		for _, ev := range due {
			if ev.CreatedAt.Before(cutoff) {
				stats.OutboxOverdueCount++
			}
		}
	}
	return stats, nil
}

// RunNightlyAuditCheckpoint verifies all audit hash chains and records entity checkpoints.
func (s *Sweeper) RunNightlyAuditCheckpoint(ctx context.Context) error {
	ents, err := s.Repo.ListActiveEntities(ctx)
	if err != nil {
		return err
	}
	day := time.Now().UTC().Format("2006-01-02")
	for _, ent := range ents {
		res, err := s.Repo.VerifyAuditScope(ctx, "", []string{ent.ID})
		if err != nil {
			return err
		}
		if !res.Valid {
			if s.Metrics != nil {
				s.Metrics.AuditVerifyFailures.Inc()
			}
			if s.Logger != nil {
				s.Logger.Error("CRITICAL audit hash-chain verification failed", "entity_id", ent.ID, "failures", res.Failures)
			}
			continue
		}
		_ = s.Repo.SaveAuditCheckpoint(ctx, ent.ID, day, int64(res.EventCount), res.RootHash)
	}
	return nil
}
