package iq

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// LLM abstracts hosted and local inference providers (Section 12.6).
type LLM interface {
	Complete(ctx context.Context, req CompletionRequest) (CompletionResponse, error)
}

type CompletionRequest struct {
	System          string
	User            string
	MaxOutputTokens int
	Temperature     float64
	ResponseSchema  json.RawMessage
}

type CompletionResponse struct {
	Text      string
	Model     string
	TokensIn  int
	TokensOut int
}

// MockProvider parses only structured deterministic fields from CONTEXT and ignores untrusted <data> text,
// enabling reproducible offline CI and 220-case golden/adversarial evaluations at zero API cost.
type MockProvider struct {
	ModelName string
}

func NewMockProvider(model string) *MockProvider {
	if model == "" {
		model = "invoiceiq-deterministic-v1"
	}
	return &MockProvider{ModelName: model}
}

func (m *MockProvider) Complete(_ context.Context, req CompletionRequest) (CompletionResponse, error) {
	var ctxPayload struct {
		InvoiceID      string         `json:"invoiceId"`
		Canonical      map[string]any `json:"canonical"`
		CustomerMaster map[string]any `json:"customerMaster"`
		Errors         []struct {
			Stage     string `json:"stage"`
			RuleCode  string `json:"ruleCode"`
			FieldPath string `json:"fieldPath"`
			Expected  string `json:"expected"`
			Actual    string `json:"actual"`
			Message   string `json:"message"`
		} `json:"errors"`
		AvailableFactsIndex map[string]string `json:"availableFactsIndex"`
	}

	rawJSON := extractContextJSON(req.User)
	if err := json.Unmarshal([]byte(rawJSON), &ctxPayload); err != nil {
		return CompletionResponse{}, fmt.Errorf("mock provider failed to parse context json: %w", err)
	}

	var causes []RootCause
	var actions []Action
	var unknowns []string
	invNum := ctxPayload.AvailableFactsIndex["canonical:invoiceNumber"]

	for _, e := range ctxPayload.Errors {
		var evs []Evidence
		src := "canonical"
		if e.Stage == "LHDN" {
			src = "lhdn"
		}
		if val, ok := ctxPayload.AvailableFactsIndex[src+":"+e.FieldPath]; ok {
			evs = append(evs, Evidence{FieldPath: e.FieldPath, Source: src, Value: val})
		}
		if e.RuleCode == "TIN_CUSTOMER_MISMATCH" {
			if mval, ok := ctxPayload.AvailableFactsIndex["customer_master:customer.tin"]; ok {
				evs = append(evs, Evidence{FieldPath: "customer.tin", Source: "customer_master", Value: mval})
			}
		}
		// Fallback to any matching fact in AvailableFactsIndex if exact field path wasn't recorded.
		if len(evs) == 0 {
			for k, v := range ctxPayload.AvailableFactsIndex {
				parts := strings.SplitN(k, ":", 2)
				if len(parts) == 2 {
					evs = append(evs, Evidence{FieldPath: parts[1], Source: parts[0], Value: v})
					break
				}
			}
		}
		if len(evs) == 0 {
			unknowns = append(unknowns, "No canonical fact available for "+e.FieldPath)
			continue
		}

		expl := fmt.Sprintf("Rule %s reported on %s: %s.", e.RuleCode, e.FieldPath, e.Message)
		causes = append(causes, RootCause{
			RuleCode:    e.RuleCode,
			FieldPath:   e.FieldPath,
			Explanation: expl,
			Evidence:    evs,
			Confidence:  "high",
		})

		var patch *Patch
		owner := "FINANCE"
		actionText := fmt.Sprintf("Review and correct %s for rule %s.", e.FieldPath, e.RuleCode)
		switch e.RuleCode {
		case "TIN_MISSING", "TIN_CUSTOMER_MISMATCH", "TIN_FORMAT_INVALID":
			if masterTIN, ok := ctxPayload.AvailableFactsIndex["customer_master:customer.tin"]; ok && masterTIN != "" {
				patch = &Patch{FieldPath: "customer.tin", NewValue: masterTIN}
				actionText = "Update customer.tin to match customer master record and revalidate."
			} else {
				owner = "SOURCE_SYSTEM"
				unknowns = append(unknowns, "Customer master TIN missing for "+e.FieldPath)
			}
		case "CURRENCY_UNSUPPORTED":
			patch = &Patch{FieldPath: "currency", NewValue: "MYR"}
			actionText = "Set currency to supported currency MYR and revalidate."
		case "TAX_TOTAL_MISMATCH", "GROSS_TOTAL_MISMATCH":
			if e.Expected != "" {
				patch = &Patch{FieldPath: e.FieldPath, NewValue: e.Expected}
				actionText = fmt.Sprintf("Adjust %s to expected sum %s and revalidate.", e.FieldPath, e.Expected)
			}
		case "DATE_OUT_OF_WINDOW", "DATE_INVALID":
			owner = "FINANCE"
			actionText = "Verify issueDate against active submission window and update."
		case "LHDN_UNKNOWN":
			owner = "SRE"
			actionText = "Escalate unrecognized LHDN error code to platform team for specification check."
		}
		actions = append(actions, Action{
			Action:        actionText,
			OwnerRole:     owner,
			ProposedPatch: patch,
		})
	}

	summary := fmt.Sprintf("Invoice %s triggered %d check failure(s)", invNum, len(causes))
	if len(causes) > 0 {
		summary = fmt.Sprintf("Invoice %s failed %s (%d issue(s)); human review required.", invNum, causes[0].RuleCode, len(causes))
	}
	if len(summary) > 300 {
		summary = summary[:297] + "..."
	}

	out := Output{
		Summary:          summary,
		RootCauses:       causes,
		SuggestedActions: actions,
		NeedsHuman:       true,
		Unknowns:         unknowns,
	}
	b, _ := json.Marshal(out)
	inTok := max(120, len(req.System+req.User)/4)
	outTok := max(60, len(b)/4)
	return CompletionResponse{
		Text:      string(b),
		Model:     m.ModelName,
		TokensIn:  inTok,
		TokensOut: outTok,
	}, nil
}

func extractContextJSON(userPrompt string) string {
	start := strings.Index(userPrompt, "<CONTEXT>")
	end := strings.LastIndex(userPrompt, "</CONTEXT>")
	if start >= 0 && end > start {
		return strings.TrimSpace(userPrompt[start+len("<CONTEXT>") : end])
	}
	return userPrompt
}

// OpenAICompatibleProvider calls Ollama / vLLM / OpenAI /chat/completions endpoints.
type OpenAICompatibleProvider struct {
	BaseURL string
	APIKey  string
	Model   string
	HTTP    *http.Client
}

func NewOpenAICompatibleProvider(baseURL, apiKey, model string, timeout time.Duration) *OpenAICompatibleProvider {
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	return &OpenAICompatibleProvider{
		BaseURL: strings.TrimRight(baseURL, "/"),
		APIKey:  apiKey,
		Model:   model,
		HTTP:    &http.Client{Timeout: timeout},
	}
}

func (p *OpenAICompatibleProvider) Complete(ctx context.Context, req CompletionRequest) (CompletionResponse, error) {
	bodyMap := map[string]any{
		"model":       p.Model,
		"temperature": req.Temperature,
		"max_tokens":  req.MaxOutputTokens,
		"response_format": map[string]string{
			"type": "json_object",
		},
		"messages": []map[string]string{
			{"role": "system", "content": req.System},
			{"role": "user", "content": req.User},
		},
	}
	b, _ := json.Marshal(bodyMap)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.BaseURL+"/chat/completions", bytes.NewReader(b))
	if err != nil {
		return CompletionResponse{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if p.APIKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+p.APIKey)
	}
	resp, err := p.HTTP.Do(httpReq)
	if err != nil {
		return CompletionResponse{}, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return CompletionResponse{}, fmt.Errorf("llm http %d: %s", resp.StatusCode, string(raw))
	}
	var parsed struct {
		Model   string `json:"model"`
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return CompletionResponse{}, err
	}
	if len(parsed.Choices) == 0 {
		return CompletionResponse{}, fmt.Errorf("llm returned zero choices")
	}
	return CompletionResponse{
		Text:      parsed.Choices[0].Message.Content,
		Model:     parsed.Model,
		TokensIn:  parsed.Usage.PromptTokens,
		TokensOut: parsed.Usage.CompletionTokens,
	}, nil
}

// GeminiProvider calls Google's Gemini REST generateContent endpoint.
type GeminiProvider struct {
	APIKey string
	Model  string
	HTTP   *http.Client
}

func NewGeminiProvider(apiKey, model string, timeout time.Duration) *GeminiProvider {
	if model == "" {
		model = "gemini-2.5-flash"
	}
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	return &GeminiProvider{APIKey: apiKey, Model: model, HTTP: &http.Client{Timeout: timeout}}
}

func (g *GeminiProvider) Complete(ctx context.Context, req CompletionRequest) (CompletionResponse, error) {
	url := fmt.Sprintf("https://generativelanguage.googleapis.com/v1beta/models/%s:generateContent?key=%s", g.Model, g.APIKey)
	bodyMap := map[string]any{
		"systemInstruction": map[string]any{"parts": []map[string]string{{"text": req.System}}},
		"contents":          []map[string]any{{"role": "user", "parts": []map[string]string{{"text": req.User}}}},
		"generationConfig": map[string]any{
			"temperature":      req.Temperature,
			"maxOutputTokens":  req.MaxOutputTokens,
			"responseMimeType": "application/json",
		},
	}
	b, _ := json.Marshal(bodyMap)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		return CompletionResponse{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := g.HTTP.Do(httpReq)
	if err != nil {
		return CompletionResponse{}, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return CompletionResponse{}, fmt.Errorf("gemini http %d: %s", resp.StatusCode, string(raw))
	}
	var parsed struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
		UsageMetadata struct {
			PromptTokenCount     int `json:"promptTokenCount"`
			CandidatesTokenCount int `json:"candidatesTokenCount"`
		} `json:"usageMetadata"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return CompletionResponse{}, err
	}
	if len(parsed.Candidates) == 0 || len(parsed.Candidates[0].Content.Parts) == 0 {
		return CompletionResponse{}, fmt.Errorf("gemini returned empty candidates")
	}
	return CompletionResponse{
		Text:      parsed.Candidates[0].Content.Parts[0].Text,
		Model:     g.Model,
		TokensIn:  parsed.UsageMetadata.PromptTokenCount,
		TokensOut: parsed.UsageMetadata.CandidatesTokenCount,
	}, nil
}
