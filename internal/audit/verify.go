package audit

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
)

// VerificationResult summarizes chain verification for an invoice or entity scope.
type VerificationResult struct {
	Valid       bool     `json:"valid"`
	EventCount  int      `json:"eventCount"`
	RootHash    string   `json:"rootHash,omitempty"`
	Failures    []string `json:"failures,omitempty"`
}

// VerifyChain validates sequential numbering, prev_hash linkage, and deterministic SHA-256 recomputation.
func VerifyChain(events []Event) VerificationResult {
	if len(events) == 0 {
		return VerificationResult{Valid: true, EventCount: 0}
	}
	var failures []string
	expectedPrev := GenesisPrevHash
	var root string
	for i, ev := range events {
		expectedSeq := i + 1
		if ev.Seq != expectedSeq {
			failures = append(failures, fmt.Sprintf("event %d has seq %d, expected %d", i, ev.Seq, expectedSeq))
		}
		if ev.PrevHash != expectedPrev {
			failures = append(failures, fmt.Sprintf("seq %d prev_hash mismatch", ev.Seq))
		}
		recomputed, err := ComputeHash(ev.PrevHash, ev)
		if err != nil {
			failures = append(failures, fmt.Sprintf("seq %d hash computation error: %v", ev.Seq, err))
		} else if recomputed != ev.Hash {
			failures = append(failures, fmt.Sprintf("seq %d hash tampered: got %s, expected %s", ev.Seq, ev.Hash, recomputed))
		}
		expectedPrev = ev.Hash
		root = ev.Hash
	}
	return VerificationResult{
		Valid:      len(failures) == 0,
		EventCount: len(events),
		RootHash:   root,
		Failures:   failures,
	}
}

// ComputeCheckpointRoot combines ordered invoice chain tip hashes into a daily entity checkpoint root.
func ComputeCheckpointRoot(tipHashes []string) string {
	h := sha256.New()
	for _, tip := range tipHashes {
		_, _ = h.Write([]byte(tip))
	}
	return hex.EncodeToString(h.Sum(nil))
}
