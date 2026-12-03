package lhdn

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"invoiceflow/internal/obs"
)

type SubmitDocument struct {
	Format       string `json:"format"`
	Document     string `json:"document"` // base64-encoded UBL payload
	DocumentHash string `json:"documentHash"`
	CodeNumber   string `json:"codeNumber"`
	InvoiceID    string `json:"invoiceId,omitempty"`
}

type SubmitRequest struct {
	Documents []SubmitDocument `json:"documents"`
}

type AcceptedDoc struct {
	UUID       string `json:"uuid"`
	CodeNumber string `json:"invoiceCodeNumber"`
}

type RejectedDoc struct {
	CodeNumber string          `json:"invoiceCodeNumber"`
	Error      json.RawMessage `json:"error"`
}

type SubmitResponse struct {
	SubmissionUID     string        `json:"submissionUid"`
	AcceptedDocuments []AcceptedDoc `json:"acceptedDocuments"`
	RejectedDocuments []RejectedDoc `json:"rejectedDocuments"`
}

type DocumentStatusError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Target  string `json:"target,omitempty"`
}

type DocumentSummary struct {
	UUID               string                `json:"uuid"`
	LongID             string                `json:"longId,omitempty"`
	CodeNumber         string                `json:"codeNumber"`
	Status             string                `json:"status"` // InProgress, Valid, Invalid, Cancelled
	ValidationErrors   []DocumentStatusError `json:"validationErrors,omitempty"`
}

type SubmissionStatusResponse struct {
	SubmissionUID     string            `json:"submissionUid"`
	OverallStatus     string            `json:"overallStatus"` // InProgress, Valid, PartiallyValid, Invalid
	DocumentSummary   []DocumentSummary `json:"documentSummary"`
}

type Client interface {
	Authenticate(ctx context.Context) (token string, ttl time.Duration, err error)
	Submit(ctx context.Context, token string, req SubmitRequest) (SubmitResponse, error)
	GetSubmission(ctx context.Context, token, submissionUID string) (SubmissionStatusResponse, error)
	LookupRecentByCode(ctx context.Context, token, codeNumber string) (submissionUID string, found bool, err error)
	CancelDocument(ctx context.Context, token, uuid, reason string) error
}

type HTTPClient struct {
	BaseURL      string
	ClientID     string
	ClientSecret string
	HTTP         *http.Client
	Metrics      *obs.Metrics
}

func NewHTTPClient(baseURL, clientID, clientSecret string, m *obs.Metrics) *HTTPClient {
	return &HTTPClient{
		BaseURL:      strings.TrimRight(baseURL, "/"),
		ClientID:     clientID,
		ClientSecret: clientSecret,
		HTTP:         &http.Client{Timeout: 15 * time.Second},
		Metrics:      m,
	}
}

func (c *HTTPClient) Authenticate(ctx context.Context) (string, time.Duration, error) {
	form := url.Values{}
	form.Set("client_id", c.ClientID)
	form.Set("client_secret", c.ClientSecret)
	form.Set("grant_type", "client_credentials")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/connect/token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return "", 0, Classify(0, 0, false, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", 0, Classify(resp.StatusCode, parseRetryAfter(resp), true, nil)
	}
	var tok struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&tok); err != nil {
		return "", 0, err
	}
	return tok.AccessToken, time.Duration(tok.ExpiresIn) * time.Second, nil
}

func (c *HTTPClient) Submit(ctx context.Context, token string, payload SubmitRequest) (SubmitResponse, error) {
	start := time.Now()
	body, err := json.Marshal(payload)
	if err != nil {
		return SubmitResponse{}, err
	}
	var wrote atomic.Bool
	trace := &httptrace.ClientTrace{
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			if info.Err == nil {
				wrote.Store(true)
			}
		},
	}
	req, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), http.MethodPost, c.BaseURL+"/api/v1.0/documentsubmissions/", bytes.NewReader(body))
	if err != nil {
		return SubmitResponse{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.HTTP.Do(req)
	if c.Metrics != nil {
		c.Metrics.LHDNRequestSeconds.WithLabelValues("submit").Observe(time.Since(start).Seconds())
	}
	if err != nil {
		c.recordMetric("submit", "transport_err")
		return SubmitResponse{}, Classify(0, 0, wrote.Load(), err)
	}
	defer resp.Body.Close()
	respBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		c.recordMetric("submit", strconv.Itoa(resp.StatusCode))
		le := Classify(resp.StatusCode, parseRetryAfter(resp), true, nil)
		le.Body = string(respBytes)
		return SubmitResponse{}, le
	}
	c.recordMetric("submit", "2xx")
	var out SubmitResponse
	if err := json.Unmarshal(respBytes, &out); err != nil {
		return SubmitResponse{}, err
	}
	return out, nil
}

func (c *HTTPClient) GetSubmission(ctx context.Context, token, submissionUID string) (SubmissionStatusResponse, error) {
	start := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/api/v1.0/documentsubmissions/"+submissionUID, nil)
	if err != nil {
		return SubmissionStatusResponse{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := c.HTTP.Do(req)
	if c.Metrics != nil {
		c.Metrics.LHDNRequestSeconds.WithLabelValues("status").Observe(time.Since(start).Seconds())
	}
	if err != nil {
		c.recordMetric("status", "transport_err")
		return SubmissionStatusResponse{}, Classify(0, 0, false, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		c.recordMetric("status", strconv.Itoa(resp.StatusCode))
		return SubmissionStatusResponse{}, Classify(resp.StatusCode, parseRetryAfter(resp), true, nil)
	}
	c.recordMetric("status", "2xx")
	var out SubmissionStatusResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return SubmissionStatusResponse{}, err
	}
	return out, nil
}

func (c *HTTPClient) LookupRecentByCode(ctx context.Context, token, codeNumber string) (string, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/api/v1.0/documents/recent?codeNumber="+url.QueryEscape(codeNumber), nil)
	if err != nil {
		return "", false, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return "", false, Classify(0, 0, false, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return "", false, Classify(resp.StatusCode, parseRetryAfter(resp), true, nil)
	}
	var out struct {
		Found         bool   `json:"found"`
		SubmissionUID string `json:"submissionUid"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", false, err
	}
	return out.SubmissionUID, out.Found, nil
}

func (c *HTTPClient) CancelDocument(ctx context.Context, token, docUUID, reason string) error {
	body, _ := json.Marshal(map[string]string{"status": "cancelled", "reason": reason})
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.BaseURL+"/api/v1.0/documents/state/"+docUUID+"/state", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return Classify(0, 0, false, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return Classify(resp.StatusCode, parseRetryAfter(resp), true, nil)
	}
	return nil
}

func (c *HTTPClient) recordMetric(endpoint, cls string) {
	if c.Metrics != nil {
		c.Metrics.LHDNRequests.WithLabelValues(endpoint, cls).Inc()
	}
}

func parseRetryAfter(resp *http.Response) time.Duration {
	if resp == nil {
		return 0
	}
	if s := resp.Header.Get("Retry-After"); s != "" {
		if sec, err := strconv.Atoi(s); err == nil && sec > 0 {
			return time.Duration(sec) * time.Second
		}
	}
	return 0
}

// EncodeDocument helper builds a base64 SubmitDocument from UBL bytes.
func EncodeDocument(format string, ublBytes []byte, hash, codeNumber, invoiceID string) SubmitDocument {
	return SubmitDocument{
		Format:       format,
		Document:     base64.StdEncoding.EncodeToString(ublBytes),
		DocumentHash: hash,
		CodeNumber:   codeNumber,
		InvoiceID:    invoiceID,
	}
}
