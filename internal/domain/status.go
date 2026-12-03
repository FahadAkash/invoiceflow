package domain

// Status represents an invoice lifecycle state (Section 10.1 & 11.5).
type Status string

const (
	StatusReceived         Status = "RECEIVED"
	StatusTransformFailed  Status = "TRANSFORM_FAILED"
	StatusTransformed      Status = "TRANSFORMED"
	StatusValidationFailed Status = "VALIDATION_FAILED"
	StatusValidated        Status = "VALIDATED"
	StatusReadyToSubmit    Status = "READY_TO_SUBMIT"
	StatusSubmitting       Status = "SUBMITTING"
	StatusSubmitted        Status = "SUBMITTED"
	StatusAccepted         Status = "ACCEPTED"
	StatusRejected         Status = "REJECTED"
	StatusCancelled        Status = "CANCELLED"
)

var AllStatuses = []Status{
	StatusReceived,
	StatusTransformFailed,
	StatusTransformed,
	StatusValidationFailed,
	StatusValidated,
	StatusReadyToSubmit,
	StatusSubmitting,
	StatusSubmitted,
	StatusAccepted,
	StatusRejected,
	StatusCancelled,
}

var allowed = map[Status][]Status{
	StatusReceived:         {StatusTransformed, StatusTransformFailed},
	StatusTransformFailed:  {StatusReceived},
	StatusTransformed:      {StatusValidated, StatusValidationFailed},
	StatusValidationFailed: {StatusValidated, StatusValidationFailed, StatusCancelled},
	StatusValidated:        {StatusReadyToSubmit},
	StatusReadyToSubmit:    {StatusSubmitting},
	StatusSubmitting:       {StatusSubmitted, StatusRejected, StatusReadyToSubmit},
	StatusSubmitted:        {StatusAccepted, StatusRejected},
	StatusAccepted:         {StatusCancelled},
}

// CanTransition returns true when transitioning directly from -> to is legal.
func CanTransition(from, to Status) bool {
	for _, s := range allowed[from] {
		if s == to {
			return true
		}
	}
	return false
}

// rank orders the happy forward path so handlers detect already-completed work.
var rank = map[Status]int{
	StatusReceived:      1,
	StatusTransformed:   2,
	StatusValidated:     3,
	StatusReadyToSubmit: 4,
	StatusSubmitting:    5,
	StatusSubmitted:     6,
	StatusAccepted:      7,
}

// AtOrPast reports whether s is at or beyond target on the forward path.
func (s Status) AtOrPast(target Status) bool {
	rs, ok1 := rank[s]
	rt, ok2 := rank[target]
	return ok1 && ok2 && rs >= rt
}

// IsTerminal reports whether no further automatic processing applies.
func (s Status) IsTerminal() bool {
	return s == StatusAccepted || s == StatusRejected || s == StatusCancelled
}
