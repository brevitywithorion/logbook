package staleness_test

import (
	"context"
	"testing"
	"time"

	"github.com/raven-clown/logbook/memory"
	"github.com/raven-clown/logbook/staleness"
)

func TestExpiry(t *testing.T) {
	until := time.Date(2027, 5, 7, 17, 0, 0, 0, time.UTC)
	tests := []struct {
		name       string
		validUntil time.Time
		now        time.Time
		want       bool
	}{
		{"zero value", time.Time{}, until, false},
		{"before", until, until.Add(-time.Second), false},
		{"exactly at", until, until, false},
		{"after", until, until.Add(time.Nanosecond), true},
		{"long after", until, until.Add(30 * 24 * time.Hour), true},
		{"other time zone", until, until.In(time.FixedZone("CST", -6*60*60)).Add(time.Minute), true},
	}
	rule := staleness.Expiry()
	if rule.Name() != "expiry" {
		t.Fatalf("Name() = %q", rule.Name())
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stale, reason, err := rule.Check(context.Background(), &memory.Memory{ValidUntil: tt.validUntil}, tt.now)
			if err != nil {
				t.Fatal(err)
			}
			if stale != tt.want {
				t.Fatalf("stale = %v, want %v", stale, tt.want)
			}
			wantReason := ""
			if tt.want {
				wantReason = "expired"
			}
			if reason != wantReason {
				t.Fatalf("reason = %q, want %q", reason, wantReason)
			}
		})
	}
}
