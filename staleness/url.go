package staleness

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"syscall"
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
	if ctx.Err() != nil {
		// The caller went away mid-probe, so the empty result says nothing about the URL.
		return probe
	}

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
	base.Transport = r.transport(base.Transport)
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

type dialHostKey struct{}

// transport returns a copy of the client's transport that checks the address
// each connection really dials, so a second DNS answer or a redirect cannot
// reach an address the URL check did not see. Proxies are turned off because
// the dial would then only see the proxy's address.
func (r *urlRule) transport(base http.RoundTripper) http.RoundTripper {
	var tr *http.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	if t, ok := base.(*http.Transport); ok {
		tr = t.Clone()
	} else {
		tr = http.DefaultTransport.(*http.Transport).Clone()
	}
	tr.Proxy = nil
	dialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second, ControlContext: r.checkDial}
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, _, err := net.SplitHostPort(addr)
		if err != nil {
			host = addr
		}
		ctx = context.WithValue(ctx, dialHostKey{}, strings.ToLower(host))
		return dialer.DialContext(ctx, network, addr)
	}
	// A custom TLS dialer would connect without the check.
	tr.DialTLSContext = nil
	tr.DialTLS = nil //nolint:staticcheck // cleared on purpose, see above
	return tr
}

// checkDial runs in net.Dialer.ControlContext, after the name is resolved and
// before the connection, with the IP address the socket connects to.
func (r *urlRule) checkDial(ctx context.Context, _, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		host = address
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return fmt.Errorf("staleness: cannot parse dial address %q", address)
	}
	if name, _ := ctx.Value(dialHostKey{}).(string); name != "" {
		if _, ok := r.allowedHosts[name]; ok {
			return nil
		}
	}
	if !r.allowAddr(addr.Unmap()) {
		return fmt.Errorf("staleness: address %s is not allowed", addr)
	}
	return nil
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

// isPrivateOrLoopback reports whether addr is not a public unicast address:
// loopback, private, link-local, unspecified, multicast and broadcast, plus the
// special-use ranges below. IPv6 forms that carry an IPv4 address (the NAT64
// well-known prefix, 6to4 and the deprecated IPv4-compatible form) are judged
// by the IPv4 address they carry.
func isPrivateOrLoopback(addr netip.Addr) bool {
	addr = addr.Unmap().WithZone("")
	if addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsUnspecified() ||
		addr.IsMulticast() {
		return true
	}
	for _, p := range specialUsePrefixes {
		if p.Contains(addr) {
			return true
		}
	}
	if addr.Is6() {
		b := addr.As16()
		switch {
		case nat64Prefix.Contains(addr), isIPv4Compatible(b):
			return isPrivateOrLoopback(netip.AddrFrom4([4]byte(b[12:16])))
		case sixToFourPrefix.Contains(addr):
			return isPrivateOrLoopback(netip.AddrFrom4([4]byte(b[2:6])))
		}
	}
	return false
}

// isIPv4Compatible reports whether b is ::a.b.c.d with a nonzero IPv4 part.
func isIPv4Compatible(b [16]byte) bool {
	for _, x := range b[:12] {
		if x != 0 {
			return false
		}
	}
	return b[12] != 0 || b[13] != 0 || b[14] != 0 || b[15] != 0
}

var (
	nat64Prefix     = netip.MustParsePrefix("64:ff9b::/96")
	sixToFourPrefix = netip.MustParsePrefix("2002::/16")

	// specialUsePrefixes are ranges that are not reachable on the public
	// internet but that the netip checks above do not cover.
	specialUsePrefixes = []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),      // "this network"
		netip.MustParsePrefix("100.64.0.0/10"),  // shared address space, carrier NAT
		netip.MustParsePrefix("192.0.0.0/24"),   // IETF protocol assignments
		netip.MustParsePrefix("192.88.99.0/24"), // deprecated 6to4 relay anycast
		netip.MustParsePrefix("198.18.0.0/15"),  // benchmarking
		netip.MustParsePrefix("240.0.0.0/4"),    // reserved, includes 255.255.255.255
		netip.MustParsePrefix("64:ff9b:1::/48"), // local-use NAT64
		netip.MustParsePrefix("100::/64"),       // discard-only
		netip.MustParsePrefix("fec0::/10"),      // deprecated site-local
	}
)
