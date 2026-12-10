package staleness

import (
	"context"
	"time"

	"github.com/raven-clown/logbook/memory"
)

// Expiry marks a memory stale once its valid_until time has passed, for
// memories the writer said stop being true at a given time.
func Expiry() memory.Rule {
	return expiry{}
}

type expiry struct{}

func (expiry) Name() string { return "expiry" }

func (expiry) Check(_ context.Context, m *memory.Memory, now time.Time) (bool, string, error) {
	if m.ValidUntil.IsZero() || !now.After(m.ValidUntil) {
		return false, "", nil
	}
	return true, "expired", nil
}
