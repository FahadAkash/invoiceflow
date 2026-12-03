package domain

import "testing"

func TestCanTransitionAllPairs(t *testing.T) {
	validPairs := map[[2]Status]bool{
		{StatusReceived, StatusTransformed}:            true,
		{StatusReceived, StatusTransformFailed}:        true,
		{StatusTransformFailed, StatusReceived}:        true,
		{StatusTransformed, StatusValidated}:           true,
		{StatusTransformed, StatusValidationFailed}:    true,
		{StatusValidationFailed, StatusValidated}:      true,
		{StatusValidationFailed, StatusValidationFailed}: true,
		{StatusValidationFailed, StatusCancelled}:      true,
		{StatusValidated, StatusReadyToSubmit}:         true,
		{StatusReadyToSubmit, StatusSubmitting}:        true,
		{StatusSubmitting, StatusSubmitted}:            true,
		{StatusSubmitting, StatusRejected}:             true,
		{StatusSubmitting, StatusReadyToSubmit}:        true,
		{StatusSubmitted, StatusAccepted}:              true,
		{StatusSubmitted, StatusRejected}:              true,
		{StatusAccepted, StatusCancelled}:              true,
	}

	for _, from := range AllStatuses {
		for _, to := range AllStatuses {
			got := CanTransition(from, to)
			want := validPairs[[2]Status{from, to}]
			if got != want {
				t.Fatalf("CanTransition(%s, %s) = %v, want %v", from, to, got, want)
			}
		}
	}
}

func TestAtOrPast(t *testing.T) {
	if !StatusAccepted.AtOrPast(StatusSubmitted) {
		t.Fatal("ACCEPTED should be AtOrPast SUBMITTED")
	}
	if !StatusValidated.AtOrPast(StatusValidated) {
		t.Fatal("VALIDATED should be AtOrPast VALIDATED")
	}
	if StatusReceived.AtOrPast(StatusValidated) {
		t.Fatal("RECEIVED must not be AtOrPast VALIDATED")
	}
	if StatusRejected.AtOrPast(StatusSubmitted) {
		t.Fatal("REJECTED is off-forward-path and must not satisfy AtOrPast")
	}
}
