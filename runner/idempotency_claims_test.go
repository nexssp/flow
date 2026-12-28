package runner

import (
	"fmt"
	"testing"
	"time"
)

func TestMaybeSweepExpiredClaims(t *testing.T) {
	t.Parallel()
	now := time.Now()
	claims := make(map[string]fileIdempotencyClaim, idempotencyClaimSweepInterval+32)
	for i := range idempotencyClaimSweepInterval + 32 {
		claims[fmt.Sprintf("expired-%d", i)] = fileIdempotencyClaim{expiresAt: now.Add(-time.Second)}
	}
	claims["live"] = fileIdempotencyClaim{expiresAt: now.Add(time.Minute)}
	nextSweep := 0
	maybeSweepExpiredClaims(claims, &nextSweep, now, func(claim fileIdempotencyClaim) time.Time {
		return claim.expiresAt
	})
	if _, exists := claims["live"]; !exists {
		t.Fatal("claim sweep removed an unexpired claim")
	}
	if len(claims) != 1 {
		t.Fatalf("claims after sweep = %d, want only the live claim", len(claims))
	}
	if nextSweep <= len(claims) {
		t.Fatalf("next sweep threshold = %d, want above retained claim count %d", nextSweep, len(claims))
	}
}
