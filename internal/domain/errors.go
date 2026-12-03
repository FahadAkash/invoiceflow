package domain

import "net/http"

// Problem represents an RFC 7807 problem+json error response (Section 11.1).
type Problem struct {
	Type     string `json:"type"`
	Title    string `json:"title"`
	Status   int    `json:"status"`
	Code     string `json:"code"`
	Detail   string `json:"detail,omitempty"`
	Instance string `json:"instance,omitempty"`
	TraceID  string `json:"traceId,omitempty"`
}

func NewProblem(status int, code, title, detail, traceID string) Problem {
	return Problem{
		Type:    "urn:invoiceflow:error:" + code,
		Title:   title,
		Status:  status,
		Code:    code,
		Detail:  detail,
		TraceID: traceID,
	}
}

func ConflictProblem(code, detail, traceID string) Problem {
	return NewProblem(http.StatusConflict, code, "Conflict", detail, traceID)
}

func ValidationProblem(code, detail, traceID string) Problem {
	return NewProblem(http.StatusUnprocessableEntity, code, "Unprocessable entity", detail, traceID)
}

func UnauthorizedProblem(detail, traceID string) Problem {
	return NewProblem(http.StatusUnauthorized, "UNAUTHORIZED", "Unauthorized", detail, traceID)
}

func ForbiddenProblem(detail, traceID string) Problem {
	return NewProblem(http.StatusForbidden, "FORBIDDEN", "Forbidden", detail, traceID)
}

func NotFoundProblem(detail, traceID string) Problem {
	return NewProblem(http.StatusNotFound, "NOT_FOUND", "Not found", detail, traceID)
}
