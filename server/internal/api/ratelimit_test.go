package api

import (
	"fmt"
	"testing"
	"time"
)

func TestAuthFailureLimiterSprayCannotEvictLockedOutBucket(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	lim := newAuthFailureLimiterWithLimit(5*time.Minute, 15)
	lim.now = func() time.Time { return now }

	// Saturate "admin" bucket with 15 failures so it is locked out.
	for i := 0; i < 15; i++ {
		lim.recordFailure("admin")
	}
	if _, limited := lim.retryAfter("admin"); !limited {
		t.Fatal("expected admin bucket to be locked out")
	}

	// Spray 5000 unique single-failure keys at later timestamps.
	now = now.Add(10 * time.Second)
	for i := 0; i < authFailureMaxTracked+500; i++ {
		lim.recordFailure(fmt.Sprintf("spray-user-%d", i))
	}

	// Actively locked-out "admin" bucket MUST NOT have been evicted by 1-failure spray buckets.
	if _, limited := lim.retryAfter("admin"); !limited {
		t.Fatal("locked-out admin bucket was evicted by spray traffic")
	}
}

func TestBoundRateLimitKeyHashesOversizedKeys(t *testing.T) {
	short := boundRateLimitKey("  Alice@Example.com ")
	if short != "alice@example.com" {
		t.Fatalf("expected normalized short key, got %q", short)
	}
	huge := string(make([]byte, 4096))
	bounded := boundRateLimitKey(huge)
	if len(bounded) > maxRateLimitKeyBytes {
		t.Fatalf("expected bounded key <= %d bytes, got %d", maxRateLimitKeyBytes, len(bounded))
	}
}
