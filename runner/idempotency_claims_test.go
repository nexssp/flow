package runner

import (
	"fmt"
	"testing"
	"time"
)

func TestMaybeSweepExpiredClaims(t *testing.T) {
	t.Parallel()
	now := time.Now()
	table := claimTable{claims: make(map[string]claimRecord, idempotencyClaimSweepInterval+32)}
	for i := range idempotencyClaimSweepInterval + 32 {
		table.claims[fmt.Sprintf("expired-%d", i)] = claimRecord{expiresAt: now.Add(-time.Second)}
	}
	table.claims["live"] = claimRecord{expiresAt: now.Add(time.Minute)}
	table.sweep(now)
	if _, exists := table.claims["live"]; !exists {
		t.Fatal("claim sweep removed an unexpired claim")
	}
	if len(table.claims) != 1 {
		t.Fatalf("claims after sweep = %d, want only the live claim", len(table.claims))
	}
	if table.sweepAt <= len(table.claims) {
		t.Fatalf("next sweep threshold = %d, want above retained claim count %d", table.sweepAt, len(table.claims))
	}
}
