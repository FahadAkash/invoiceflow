package iq

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/hibiken/asynq"

	"invoiceflow/internal/domain"
	"invoiceflow/internal/obs"
	"invoiceflow/internal/queue"
	"invoiceflow/internal/rules"
	"invoiceflow/internal/store"
	"invoiceflow/internal/store/objectstore"
)

type Service struct {
	Repo            store.Repository
	Objects         objectstore.ObjectStore
	LLM             LLM
	Engine          *rules.Engine
	Metrics         *obs.Metrics
	ModelName       string
	MaxOutputTokens int
	DailyBudget     int
	SpikeMultiplier int
	SpikeMinCount   int

	mu         sync.Mutex
	dailySpent map[string]int
}

func NewService(repo store.Repository, objs objectstore.ObjectStore, llm LLM, model string, budget, maxTokens int, m *obs.Metrics) *Service {
	if llm == nil {
		llm = NewMockProvider(model)
	}
	if model == "" {
		model = "invoiceiq-deterministic-v1"
	}
	if maxTokens <= 0 {
		maxTokens = 800
	}
	if budget <= 0 {
		budget = 500000
	}
	return &Service{
		Repo:            repo,
		Objects:         objs,
		LLM:             llm,
		Engine:          rules.NewEngine(),
		Metrics:         m,
		ModelName:       model,
		MaxOutputTokens: maxTokens,
		DailyBudget:     budget,
		SpikeMultiplier: 3,
		SpikeMinCount:   20,
		dailySpent:      make(map[string]int),
	}
}

func (s *Service) ProcessTask(ctx context.Context, t *asynq.Task) error {
	var p queue.InvoicePayload
	if err := json.Unmarshal(t.Payload(), &p); err != nil {
		return fmt.Errorf("decode iq payload: %w", asynq.SkipRetry)
	}
	_, err := s.InvestigateInvoice(ctx, p.InvoiceID, "AUTO", "worker:iq")
	return err
}

// InvestigateInvoice builds redacted context, checks input_hash cache & budget, calls LLM, verifies, retries once or falls back.
func (s *Service) InvestigateInvoice(ctx context.Context, invoiceID, trigger, createdBy string) (store.AIInvestigation, error) {
	start := time.Now()
	inv, err := s.Repo.GetInvoice(ctx, invoiceID, nil)
	if err != nil {
		return store.AIInvestigation{}, err
	}
	errs, err := s.Repo.GetValidationErrors(ctx, invoiceID)
	if err != nil {
		return store.AIInvestigation{}, err
	}
	var cust *store.Customer
	if inv.Canonical != nil && inv.Canonical.Customer.ExternalID != "" {
		cust, _ = s.Repo.GetCustomerByExternalID(ctx, inv.EntityID, inv.Canonical.Customer.ExternalID)
	}

	var defPtr *rules.Definition
	if rs, err := s.Repo.GetActiveRuleSet(ctx); err == nil {
		if parsed, err := rules.ParseDefinition(rs.Definition); err == nil {
			defPtr = &parsed
		}
	}

	simCount := 0
	if len(errs) > 0 {
		_, simCount, _ = s.Repo.ListSimilarFailures(ctx, inv.EntityID, errs[0].RuleCode, 3)
	}

	red := Redact(inv, errs, cust, rules.CatalogDescriptions, simCount)
	contextBytes, err := marshalNoEscape(red.PromptPayload)
	if err != nil {
		return store.AIInvestigation{}, err
	}
	sum := sha256.Sum256(append(contextBytes, []byte("|"+PromptVersion+"|"+s.ModelName)...))
	inputHash := hex.EncodeToString(sum[:])

	// Cache lookup by input_hash (Section 12.8).
	if cached, err := s.Repo.GetAIInvestigationByHash(ctx, inv.EntityID, inputHash); err == nil && cached != nil {
		return *cached, nil
	}

	snapKey := fmt.Sprintf("ai-context/%s/%s/%s.json", inv.EntityID, inv.ID, inputHash[:12])
	if s.Objects != nil {
		_ = s.Objects.Put(ctx, snapKey, contextBytes, "application/json")
	}

	// Update deterministic pattern clustering (Section 12.7).
	var patternID string
	if len(errs) > 0 {
		pKey := fmt.Sprintf("%s:%s:%s:%s:%s", errs[0].Stage, errs[0].RuleCode, errs[0].FieldPath, inv.SourceSystem, inv.MappingVersion)
		now := time.Now().UTC()
		pat, perr := s.Repo.UpsertAIPattern(ctx, store.AIPattern{
			EntityID:        inv.EntityID,
			PatternKey:      pKey,
			Stage:           errs[0].Stage,
			RuleCode:        errs[0].RuleCode,
			FieldPath:       errs[0].FieldPath,
			SourceSystem:    inv.SourceSystem,
			FirstSeen:       now,
			LastSeen:        now,
			OccurrenceCount: max(1, simCount),
		})
		if perr == nil {
			patternID = pat.ID
		}
	}

	// Daily token budget check -> template fallback if exhausted.
	if !s.hasBudget(inv.EntityID) {
		return s.storeFallback(ctx, inv, errs, patternID, trigger, inputHash, snapKey, createdBy, []string{"daily token budget exhausted"}, 0, 0, start)
	}

	userPrompt := fmt.Sprintf("<CONTEXT>\n%s\n</CONTEXT>\nAnalyze the failures above and return one JSON object matching the required schema.", string(contextBytes))

	var finalOut Output
	var tokensIn, tokensOut int
	var violations []string
	succeeded := false

	for attempt := 0; attempt < 2; attempt++ {
		prompt := userPrompt
		if attempt == 1 && len(violations) > 0 {
			prompt += "\n\nYour previous response violated grounding checks:\n- " + strings.Join(violations, "\n- ") + "\nFix every violation using ONLY facts inside <CONTEXT>."
		}
		resp, err := s.LLM.Complete(ctx, CompletionRequest{
			System:          SystemPrompt,
			User:            prompt,
			MaxOutputTokens: s.MaxOutputTokens,
			Temperature:     0,
		})
		if err != nil {
			violations = append(violations, err.Error())
			continue
		}
		tokensIn += resp.TokensIn
		tokensOut += resp.TokensOut
		s.recordSpend(inv.EntityID, resp.TokensIn+resp.TokensOut)
		if s.Metrics != nil {
			s.Metrics.AITokens.WithLabelValues("in").Add(float64(resp.TokensIn))
			s.Metrics.AITokens.WithLabelValues("out").Add(float64(resp.TokensOut))
		}

		parsed, perr := ParseOutput(resp.Text)
		if perr != nil {
			violations = []string{"invalid JSON schema: " + perr.Error()}
			s.recordViolations(violations)
			continue
		}
		violations = VerifyAndDryRun(ctx, &parsed, red.Context, defPtr, inv.EntityID, inv.ID, inv.Canonical, s.Engine, s.Repo, red.TokenToRaw)
		if len(violations) == 0 {
			finalOut = parsed
			succeeded = true
			break
		}
		s.recordViolations(violations)
	}

	if !succeeded {
		return s.storeFallback(ctx, inv, errs, patternID, trigger, inputHash, snapKey, createdBy, violations, tokensIn, tokensOut, start)
	}

	// Render pseudonymized tokens back for authorized Finance/SRE operator display.
	unredactOutput(&finalOut, red.TokenToRaw)

	outJSON, _ := json.Marshal(finalOut)
	verJSON, _ := json.Marshal(map[string]any{"passed": true, "violations": []string{}})
	record := store.AIInvestigation{
		EntityID:           inv.EntityID,
		InvoiceID:          inv.ID,
		PatternID:          patternID,
		Trigger:            trigger,
		Status:             "DONE",
		Model:              s.ModelName,
		PromptVersion:      PromptVersion,
		InputHash:          inputHash,
		ContextSnapshotKey: snapKey,
		Output:             outJSON,
		Verification:       verJSON,
		TokensIn:           tokensIn,
		TokensOut:          tokensOut,
		LatencyMs:          int(time.Since(start).Milliseconds()),
		CreatedBy:          createdBy,
	}
	if s.Metrics != nil {
		s.Metrics.AIInvestigations.WithLabelValues("DONE").Inc()
	}
	return s.Repo.SaveAIInvestigation(ctx, record)
}

func (s *Service) storeFallback(
	ctx context.Context,
	inv domain.Invoice,
	errs []domain.ValidationError,
	patternID, trigger, inputHash, snapKey, createdBy string,
	violations []string,
	tokensIn, tokensOut int,
	start time.Time,
) (store.AIInvestigation, error) {
	var causes []RootCause
	var actions []Action
	for _, ve := range errs {
		desc := rules.CatalogDescriptions[ve.RuleCode]
		if desc == "" {
			desc = ve.Message
		}
		causes = append(causes, RootCause{
			RuleCode:    ve.RuleCode,
			FieldPath:   ve.FieldPath,
			Explanation: desc,
			Evidence:    []Evidence{{FieldPath: ve.FieldPath, Source: "canonical", Value: ve.Actual}},
			Confidence:  "high",
		})
		actions = append(actions, Action{
			Action:    "Inspect " + ve.FieldPath + " and resolve " + ve.RuleCode,
			OwnerRole: "FINANCE",
		})
	}
	fb := Output{
		Summary:          fmt.Sprintf("Template explanation for %s (%d deterministic check issue(s)).", inv.InvoiceNumber, len(errs)),
		RootCauses:       causes,
		SuggestedActions: actions,
		NeedsHuman:       true,
	}
	outJSON, _ := json.Marshal(fb)
	verJSON, _ := json.Marshal(map[string]any{"passed": false, "fallback": true, "violations": violations})
	if s.Metrics != nil {
		s.Metrics.AIInvestigations.WithLabelValues("FALLBACK").Inc()
	}
	return s.Repo.SaveAIInvestigation(ctx, store.AIInvestigation{
		EntityID:           inv.EntityID,
		InvoiceID:          inv.ID,
		PatternID:          patternID,
		Trigger:            trigger,
		Status:             "FALLBACK",
		Model:              s.ModelName,
		PromptVersion:      PromptVersion,
		InputHash:          inputHash,
		ContextSnapshotKey: snapKey,
		Output:             outJSON,
		Verification:       verJSON,
		TokensIn:           tokensIn,
		TokensOut:          tokensOut,
		LatencyMs:          int(time.Since(start).Milliseconds()),
		CreatedBy:          createdBy,
	})
}

func (s *Service) hasBudget(entityID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := entityID + ":" + time.Now().UTC().Format("2006-01-02")
	return s.dailySpent[key] < s.DailyBudget
}

func (s *Service) recordSpend(entityID string, tokens int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := entityID + ":" + time.Now().UTC().Format("2006-01-02")
	s.dailySpent[key] += tokens
}

func (s *Service) recordViolations(violations []string) {
	if s.Metrics == nil {
		return
	}
	for _, v := range violations {
		kind := "grounding"
		switch {
		case strings.Contains(v, "compliance verdict"):
			kind = "verdict_language"
		case strings.Contains(v, "JSON"):
			kind = "schema"
		}
		s.Metrics.AIVerifierViolations.WithLabelValues(kind).Inc()
	}
}

func marshalNoEscape(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSpace(buf.Bytes()), nil
}

func unredactOutput(out *Output, tokToRaw map[string]string) {
	repl := func(s string) string {
		for tok, raw := range tokToRaw {
			s = strings.ReplaceAll(s, tok, raw)
		}
		return s
	}
	out.Summary = repl(out.Summary)
	for i := range out.RootCauses {
		out.RootCauses[i].Explanation = repl(out.RootCauses[i].Explanation)
		for j := range out.RootCauses[i].Evidence {
			out.RootCauses[i].Evidence[j].Value = repl(out.RootCauses[i].Evidence[j].Value)
		}
	}
	for i := range out.SuggestedActions {
		out.SuggestedActions[i].Action = repl(out.SuggestedActions[i].Action)
		if out.SuggestedActions[i].ProposedPatch != nil {
			out.SuggestedActions[i].ProposedPatch.NewValue = repl(out.SuggestedActions[i].ProposedPatch.NewValue)
		}
	}
}
