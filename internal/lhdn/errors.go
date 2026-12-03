package lhdn

import (
	"fmt"
	"time"
)

type Kind int

const (
	KindTransient   Kind = iota // failed before the request was written
	KindAmbiguous               // failed after the request was written
	KindRateLimited             // HTTP 429
	KindAuth                    // HTTP 401
	KindServer                  // HTTP 5xx
	KindRequest                 // other 4xx: request shape invalid
)

type Error struct {
	Kind       Kind
	Status     int
	RetryAfter time.Duration
	Body       string
	Err        error
}

func (e *Error) Error() string {
	return fmt.Sprintf("lhdn error kind=%d status=%d: %v", e.Kind, e.Status, e.Err)
}

func (e *Error) Unwrap() error { return e.Err }

// Classify maps a transport result to an Error.
// wrote reports whether the request body was fully written (captured via httptrace.WroteRequest).
func Classify(status int, retryAfter time.Duration, wrote bool, err error) *Error {
	switch {
	case err != nil && wrote:
		return &Error{Kind: KindAmbiguous, Err: err}
	case err != nil:
		return &Error{Kind: KindTransient, Err: err}
	case status == 429:
		if retryAfter <= 0 {
			retryAfter = 5 * time.Second
		}
		return &Error{Kind: KindRateLimited, Status: status, RetryAfter: retryAfter}
	case status == 401:
		return &Error{Kind: KindAuth, Status: status}
	case status >= 500:
		return &Error{Kind: KindServer, Status: status}
	case status >= 400:
		return &Error{Kind: KindRequest, Status: status}
	}
	return nil
}
