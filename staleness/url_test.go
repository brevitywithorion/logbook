package staleness_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/raven-clown/logbook/memory"
	"github.com/raven-clown/logbook/staleness"
)

func TestURLRule(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	confirmed := now.Add(-24 * time.Hour)

	t.Run("200 ok is not stale", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodHead {
				t.Errorf("expected HEAD, got %s", r.Method)
			}
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		rule := staleness.URL(srv.Client(), staleness.AllowPrivate("127.0.0.1", "::1"))
		if rule.Name() != "url" {
			t.Fatalf("Name() = %q, want %q", rule.Name(), "url")
		}
		stale, reason, err := rule.Check(context.Background(), &memory.Memory{
			Refs:            []string{srv.URL + "/doc"},
			LastConfirmedAt: confirmed,
		}, now)
		if err != nil || stale || reason != "" {
			t.Fatalf("got (%v, %q, %v), want (false, empty, nil)", stale, reason, err)
		}
	})

	for _, tc := range []struct {
		name   string
		status int
	}{
		{"404 marks ref gone", http.StatusNotFound},
		{"410 marks ref gone", http.StatusGone},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
			}))
			defer srv.Close()

			target := srv.URL + "/missing"
			rule := staleness.URL(srv.Client(), staleness.AllowPrivate("127.0.0.1", "::1"))
			stale, reason, err := rule.Check(context.Background(), &memory.Memory{
				Refs:      []string{target},
				CreatedAt: confirmed,
			}, now)
			want := "ref gone: " + target
			if err != nil || !stale || reason != want {
				t.Fatalf("got (%v, %q, %v), want (true, %q, nil)", stale, reason, err, want)
			}
		})
	}

	t.Run("405 falls back to GET", func(t *testing.T) {
		var sawHead, sawGet atomic.Bool
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case http.MethodHead:
				sawHead.Store(true)
				w.WriteHeader(http.StatusMethodNotAllowed)
			case http.MethodGet:
				sawGet.Store(true)
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()

		target := srv.URL + "/get-only"
		rule := staleness.URL(srv.Client(), staleness.AllowPrivate("127.0.0.1", "::1"))
		stale, reason, err := rule.Check(context.Background(), &memory.Memory{
			Refs:      []string{target},
			CreatedAt: confirmed,
		}, now)
		if !sawHead.Load() || !sawGet.Load() {
			t.Fatalf("expected HEAD then GET, got head=%v get=%v", sawHead.Load(), sawGet.Load())
		}
		want := "ref gone: " + target
		if err != nil || !stale || reason != want {
			t.Fatalf("got (%v, %q, %v), want (true, %q, nil)", stale, reason, err, want)
		}
	})

	t.Run("recent Last-Modified marks ref changed", func(t *testing.T) {
		modTime := confirmed.Add(time.Hour)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Last-Modified", modTime.UTC().Format(http.TimeFormat))
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		target := srv.URL + "/updated"
		rule := staleness.URL(srv.Client(), staleness.AllowPrivate("127.0.0.1", "::1"))
		stale, reason, err := rule.Check(context.Background(), &memory.Memory{
			Refs:            []string{target},
			CreatedAt:       confirmed.Add(-24 * time.Hour),
			LastConfirmedAt: confirmed,
		}, now)
		want := "ref changed: " + target
		if err != nil || !stale || reason != want {
			t.Fatalf("got (%v, %q, %v), want (true, %q, nil)", stale, reason, err, want)
		}

		// Older than LastConfirmedAt should not be stale (also exercises cache hit).
		stale, reason, err = rule.Check(context.Background(), &memory.Memory{
			Refs:            []string{target},
			LastConfirmedAt: modTime.Add(time.Minute),
		}, now.Add(5*time.Minute))
		if err != nil || stale || reason != "" {
			t.Fatalf("got (%v, %q, %v), want (false, empty, nil)", stale, reason, err)
		}
	})

	t.Run("timeout returns not stale without error", func(t *testing.T) {
		release := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			<-release
			w.WriteHeader(http.StatusNotFound)
		}))
		defer func() {
			close(release)
			srv.Close()
		}()

		client := srv.Client()
		client.Timeout = 50 * time.Millisecond
		rule := staleness.URL(client, staleness.AllowPrivate("127.0.0.1", "::1"))
		stale, reason, err := rule.Check(context.Background(), &memory.Memory{
			Refs:      []string{srv.URL + "/slow"},
			CreatedAt: confirmed,
		}, now)
		if err != nil || stale || reason != "" {
			t.Fatalf("got (%v, %q, %v), want (false, empty, nil)", stale, reason, err)
		}
	})

	t.Run("refuses private and loopback addresses by default", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			w.WriteHeader(http.StatusNotFound)
		}))
		defer srv.Close()

		rule := staleness.URL(srv.Client())
		stale, reason, err := rule.Check(context.Background(), &memory.Memory{
			Refs:      []string{srv.URL + "/secret"},
			CreatedAt: confirmed,
		}, now)
		if err != nil || stale || reason != "" {
			t.Fatalf("got (%v, %q, %v), want (false, empty, nil)", stale, reason, err)
		}
		if hits.Load() != 0 {
			t.Fatalf("expected 0 hits to loopback server, got %d", hits.Load())
		}
	})

	t.Run("caches probes per URL for one hour", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			w.WriteHeader(http.StatusNotFound)
		}))
		defer srv.Close()

		target := srv.URL + "/cached"
		rule := staleness.URL(srv.Client(), staleness.AllowPrivate("127.0.0.1", "::1"))
		m := &memory.Memory{Refs: []string{target}, CreatedAt: confirmed}

		if stale, _, _ := rule.Check(context.Background(), m, now); !stale {
			t.Fatal("expected stale on first check")
		}
		if stale, _, _ := rule.Check(context.Background(), m, now.Add(30*time.Minute)); !stale {
			t.Fatal("expected stale on cached check")
		}
		if hits.Load() != 1 {
			t.Fatalf("expected 1 server hit within cache TTL, got %d", hits.Load())
		}
		if stale, _, _ := rule.Check(context.Background(), m, now.Add(61*time.Minute)); !stale {
			t.Fatal("expected stale after cache expiry")
		}
		if hits.Load() != 2 {
			t.Fatalf("expected 2 server hits after cache TTL, got %d", hits.Load())
		}
	})

	t.Run("enforces redirect limit of 3", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := hits.Add(1)
			if n <= 4 {
				http.Redirect(w, r, "/hop", http.StatusFound)
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}))
		defer srv.Close()

		rule := staleness.URL(srv.Client(), staleness.AllowPrivate("127.0.0.1", "::1"))
		stale, reason, err := rule.Check(context.Background(), &memory.Memory{
			Refs:      []string{srv.URL + "/start"},
			CreatedAt: confirmed,
		}, now)
		if err != nil || stale || reason != "" {
			t.Fatalf("got (%v, %q, %v), want (false, empty, nil)", stale, reason, err)
		}
		if hits.Load() > 4 {
			t.Fatalf("expected at most 4 requests (initial + 3 redirects), got %d", hits.Load())
		}
	})
}
