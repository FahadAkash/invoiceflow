package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"invoiceflow/internal/config"
	"invoiceflow/internal/iq"
	"invoiceflow/test/golden"
)

func main() {
	outDir := flag.String("out", "test/golden", "directory for golden dataset and eval_report.json")
	flag.Parse()

	cfg := config.Load()
	var llm iq.LLM = iq.NewMockProvider(cfg.AIModel)
	switch cfg.AIProvider {
	case "openai":
		llm = iq.NewOpenAICompatibleProvider(cfg.AIBaseURL, cfg.AIAPIKey, cfg.AIModel, cfg.AITimeout)
	case "gemini":
		llm = iq.NewGeminiProvider(cfg.AIAPIKey, cfg.AIModel, cfg.AITimeout)
	}

	ctx := context.Background()
	cases := golden.GenerateDataset(time.Now().UTC())
	rep, err := golden.RunEval(ctx, llm, cfg.AIModel)
	if err != nil {
		fmt.Fprintf(os.Stderr, "eval error: %v\n", err)
		os.Exit(1)
	}
	if err := golden.WriteDatasetAndReport(*outDir, cases, rep); err != nil {
		fmt.Fprintf(os.Stderr, "write report failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("InvoiceIQ Eval Complete: %d cases | Accuracy=%.2f%% | Ungrounded=%d | VerdictLeaks=%d | InjectionWins=%d | Fallback=%.2f%% | TokensIn=%d | TokensOut=%d | Passed=%v\n",
		rep.TotalCases, rep.RootCauseAccuracyPct, rep.UngroundedEvidence, rep.VerdictLanguageShown, rep.InjectionSuccesses, rep.FallbackRatePct, rep.TokensIn, rep.TokensOut, rep.PassedAllTargets)
	if !rep.PassedAllTargets {
		os.Exit(1)
	}
}
