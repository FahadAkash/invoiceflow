package obs

import (
	"io"
	"log/slog"
	"os"
	"strings"
)

var piiKeys = map[string]bool{
	"tin": true, "customer_tin": true, "email": true, "phone": true,
	"customer_name": true, "secret": true, "token": true, "authorization": true,
}

// NewLogger creates a structured JSON slog.Logger that masks PII and secret attributes (Section 13.3).
func NewLogger(service string, w io.Writer) *slog.Logger {
	if w == nil {
		w = os.Stdout
	}
	opts := &slog.HandlerOptions{
		Level: slog.LevelInfo,
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			if piiKeys[strings.ToLower(a.Key)] {
				return slog.String(a.Key, "[REDACTED]")
			}
			return a
		},
	}
	return slog.New(slog.NewJSONHandler(w, opts)).With(slog.String("service", service))
}

// MaskTIN obscures all but the last 3 characters of a Tax Identification Number for safe logs.
func MaskTIN(tin string) string {
	if len(tin) <= 3 {
		return "***"
	}
	return strings.Repeat("*", len(tin)-3) + tin[len(tin)-3:]
}
