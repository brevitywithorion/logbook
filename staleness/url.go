package staleness

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/raven-clown/logbook/memory"
)

const (
	defaultURLTimeout      = 5 * time.Second
	defaultURLCacheTTL     = time.Hour
	defaultURLMaxRedirects = 3
)

// URLOption configures the url staleness rule.
type URLOption func(*urlRule)

// AllowPrivate allows the url staleness rule to contact specific private or
// loopback hosts, IP addresses, or CIDRs (for example "127.0.0.1", "localhost",
// or "10.0.0.0/8").
func AllowPrivate(entries ...string) URLOption {
	return func(r *urlRule) {
		for _, raw := range entries {
			e := strings.TrimSpace(raw)
			if e == "" {
				continue
			}
			if prefix, err := netip.ParsePrefix(e); err == nil {
				r.allowedPrefixes = append(r.allowedPrefixes, prefix)
				continue
			}
			if addr, err := netip.ParseAddr(e); err == nil {
				r.allowedAddrs = append(r.allowedAddrs, addr.Unmap())
				continue
			}
			r.allowedHosts[strings.ToLower(e)] = struct{}{}
		}
	}
}

// URL returns a staleness rule named "url" that probes http and https entries
// in a memory's Refs with HEAD (falling back to GET on 405). A 404 or 410
// marks the memory stale with "ref gone: <url>", and a Last-Modified header
// newer than LastConfirmedAt (or CreatedAt) marks it stale with
// "ref changed: <url>".
func URL(client *http.Client, opts ...URLOption) memory.Rule {
	r := &urlRule{
		baseClient:   client,
		timeout:      defaultURLTimeout,
		cacheTTL:     defaultURLCacheTTL,
		maxRedirects: defaultURLMaxRedirects,
		allowedHosts: make(map[string]struct{}),
		cache:        make(map[string]urlCacheEntry),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	return r
}

type urlProbe struct {
	status       int
	lastModified time.Time
	ok           bool
}

type urlCacheEntry struct {
	probe     urlProbe
	expiresAt time.Time
}

type urlRule struct {
	baseClient      *http.Client
	timeout         time.Duration
	cacheTTL        time.Duration
	maxRedirects    int
	allowedHosts    map[string]struct{}
	allowedAddrs    []netip.Addr
	allowedPrefixes []netip.Prefix

	mu    sync.Mutex
	cache map[string]urlCacheEntry
}

func (*urlRule) Name() string { return "url" }

func (r *urlRule) Check(ctx context.Context, m *memory.Memory, now time.Time) (bool, string, error) {
	refTime := m.LastConfirmedAt
	if refTime.IsZero() {
		refTime = m.CreatedAt
	}
	for _, ref := range m.Refs {
		u, err := url.Parse(ref)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
			continue
		}
		probe := r.cachedProbe(ctx, ref, u, now)
		if !probe.ok {
			continue
		}
		if probe.status == http.StatusNotFound || probe.status == http.StatusGone {
			return true, "ref gone: " + ref, nil
		}
		if !probe.lastModified.IsZero() && !refTime.IsZero() && probe.lastModified.After(refTime) {
			return true, "ref changed: " + ref, nil
		}
	}
	return false, "", nil
}

func (r *urlRule) cachedProbe(ctx context.Context, rawURL string, u *url.URL, now time.Time) urlProbe {
	r.mu.Lock()
	if entry, ok := r.cache[rawURL]; ok && now.Before(entry.expiresAt) {
		r.mu.Unlock()
		return entry.probe
	}
	r.mu.Unlock()

	probe := r.doProbe(ctx, rawURL, u)

	r.mu.Lock()
	r.cache[rawURL] = urlCacheEntry{
		probe:     probe,
		expiresAt: now.Add(r.cacheTTL),
	}
	r.mu.Unlock()
	return probe
}

func (r *urlRule) doProbe(ctx context.Context, rawURL string, u *url.URL) urlProbe {
	reqCtx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	if !r.allowURL(reqCtx, u) {
		return urlProbe{}
	}

	client := r.httpClient(reqCtx)
	probe, status := r.send(reqCtx, client, http.MethodHead, rawURL)
	if status == http.StatusMethodNotAllowed {
		probe, _ = r.send(reqCtx, client, http.MethodGet, rawURL)
	}
	return probe
}

func (r *urlRule) send(ctx context.Context, client *http.Client, method, rawURL string) (urlProbe, int) {
	req, err := http.NewRequestWithContext(ctx, method, rawURL, nil)
	if err != nil {
		return urlProbe{}, 0
	}
	resp, err := client.Do(req)
	if err != nil {
		return urlProbe{}, 0
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()

	var lastMod time.Time
	if hdr := resp.Header.Get("Last-Modified"); hdr != "" {
		if parsed, err := http.ParseTime(hdr); err == nil {
			lastMod = parsed
		}
	}
	return urlProbe{status: resp.StatusCode, lastModified: lastMod, ok: true}, resp.StatusCode
}

func (r *urlRule) httpClient(ctx context.Context) *http.Client {
	var base http.Client
	if r.baseClient != nil {
		base = *r.baseClient
	}
	if base.Timeout == 0 || base.Timeout > r.timeout {
		base.Timeout = r.timeout
	}
	base.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= r.maxRedirects {
			return errors.New("too many redirects")
		}
		if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
			return errors.New("unsupported redirect scheme")
		}
		if !r.allowURL(ctx, req.URL) {
			return errors.New("redirect target blocked")
		}
		return nil
	}
	return &base
}

func (r *urlRule) allowURL(ctx context.Context, u *url.URL) bool {
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return false
	}
	if _, ok := r.allowedHosts[host]; ok {
		return true
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return r.allowAddr(addr.Unmap())
	}
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil || len(addrs) == 0 {
		return false
	}
	for _, addr := range addrs {
		if !r.allowAddr(addr.Unmap()) {
			return false
		}
	}
	return true
}

func (r *urlRule) allowAddr(addr netip.Addr) bool {
	if !isPrivateOrLoopback(addr) {
		return true
	}
	for _, a := range r.allowedAddrs {
		if a == addr {
			return true
		}
	}
	for _, p := range r.allowedPrefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func isPrivateOrLoopback(addr netip.Addr) bool {
	return addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsUnspecified() ||
		addr.IsMulticast()
}
