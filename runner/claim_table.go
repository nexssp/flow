package runner

import (
	"sync"
	"time"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"
)

const idempotencyClaimSweepInterval = 64

type claimRecord struct {
	token       string
	requestHash string
	expiresAt   time.Time
}

// claimTable owns in-process idempotency lease claims. Complete, release, and
// renewal share one expiry and sweep policy across file and scoped stores.
type claimTable struct {
	mu      sync.Mutex
	claims  map[string]claimRecord
	sweepAt int
}

// sweep removes expired claims at an amortized interval. Live claims are never
// removed.
func (t *claimTable) sweep(now time.Time) {
	if len(t.claims) < t.sweepAt {
		return
	}
	for key, claim := range t.claims {
		if !now.Before(claim.expiresAt) {
			delete(t.claims, key)
		}
	}
	t.sweepAt = len(t.claims) + idempotencyClaimSweepInterval
}

// claim checks for an already completed response, then returns a conflicting,
// in-progress, or newly acquired lease. completed is called while the table is
// locked so the persistent-store check and in-process claim are atomic.
func (t *claimTable) claim(now time.Time, key, requestHash string, leaseTTL time.Duration, label string, completed func() (action.IdempotencyClaim, bool, error)) (action.IdempotencyClaim, error) {
	if leaseTTL <= 0 {
		leaseTTL = action.DefaultIdempotencyLeaseTTL
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.sweep(now)
	if completed != nil {
		claim, decided, err := completed()
		if err != nil {
			return action.IdempotencyClaim{}, err
		}
		if decided {
			return claim, nil
		}
	}
	if claim, exists := t.claims[key]; exists {
		if now.Before(claim.expiresAt) {
			if claim.requestHash != requestHash {
				return action.IdempotencyClaim{State: action.IdempotencyClaimConflict}, nil
			}
			return action.IdempotencyClaim{State: action.IdempotencyClaimInProgress}, nil
		}
		delete(t.claims, key)
	}
	token, err := newFileJournalToken()
	if err != nil {
		return action.IdempotencyClaim{}, xerr.Internal("create "+label+" idempotency claim", err)
	}
	if t.claims == nil {
		t.claims = make(map[string]claimRecord)
	}
	t.claims[key] = claimRecord{token: token, requestHash: requestHash, expiresAt: now.Add(leaseTTL)}
	return action.IdempotencyClaim{State: action.IdempotencyClaimAcquired, Token: token}, nil
}

// complete validates the lease, runs commit while holding the claim lock, and
// removes the lease only when commit succeeds.
func (t *claimTable) complete(now time.Time, key, token string, commit func(claimRecord) error) (bool, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	claim, found := t.claims[key]
	if !found || claim.token != token || !now.Before(claim.expiresAt) {
		return false, nil
	}
	if err := commit(claim); err != nil {
		return false, err
	}
	delete(t.claims, key)
	return true, nil
}

// release removes a matching claim and reports whether the token mismatched.
func (t *claimTable) release(key, token string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	claim, found := t.claims[key]
	if !found {
		return false
	}
	if claim.token != token {
		return true
	}
	delete(t.claims, key)
	return false
}

// renew extends a valid, matching lease.
func (t *claimTable) renew(now time.Time, key, token string, leaseTTL time.Duration) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	claim, found := t.claims[key]
	if !found || claim.token != token || !now.Before(claim.expiresAt) {
		return false
	}
	claim.expiresAt = now.Add(leaseTTL)
	t.claims[key] = claim
	return true
}
