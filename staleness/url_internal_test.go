package staleness

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"sync/atomic"
	"testing"
)

func TestIsPrivateOrLoopback(t *testing.T) {
	tests := []struct {
		addr string
		want bool
	}{
		{"100.64.0.1", true},
		{"100.127.255.254", true},
		{"100.63.255.255", false},
		{"100.128.0.0", false},
		{"64:ff9b::a9fe:a9fe", true},
		{"64:ff9b::7f00:1", true},
		{"64:ff9b::a00:1", true},
		{"64:ff9b::808:808", false},
		{"64:ff9b:1::808:808", true},
		{"192.0.0.1", true},
		{"192.0.0.255", true},
		{"192.0.1.1", false},
		{"192.0.2.1", false},
		{"255.255.255.255", true},
		{"240.0.0.1", true},
		{"0.1.2.3", true},
		{"192.88.99.1", true},
		{"198.18.0.1", true},
		{"198.19.255.255", true},
		{"198.20.0.1", false},
		{"::7f00:1", true},
		{"::a9fe:a9fe", true},
		{"::808:808", false},
		{"2002:7f00:1::1", true},
		{"2002:808:808::1", false},
		{"fec0::1", true},
		{"100::1", true},
		{"fe80::1%eth0", true},
		{"::ffff:127.0.0.1", true},
		{"::ffff:100.64.0.1", true},
		{"127.0.0.1", true},
		{"10.0.0.1", true},
		{"169.254.169.254", true},
		{"0.0.0.0", true},
		{"8.8.8.8", false},
		{"1.1.1.1", false},
		{"2606:4700::1111", false},
		{"::1", true},
		{"::", true},
	}
	for _, tt := range tests {
		t.Run(tt.addr, func(t *testing.T) {
			if got := isPrivateOrLoopback(netip.MustParseAddr(tt.addr)); got != tt.want {
				t.Fatalf("isPrivateOrLoopback(%s) = %v, want %v", tt.addr, got, tt.want)
			}
		})
	}
}

// TestCheckDialRefusesReboundAddress checks the dial hook directly: the URL
// check may have seen a public answer, but the address the socket connects to
// is what counts.
func TestCheckDialRefusesReboundAddress(t *testing.T) {
	r := URL(nil).(*urlRule)
	ctx := context.WithValue(context.Background(), dialHostKey{}, "rebind.example")
	for _, address := range []string{"127.0.0.1:80", "[::1]:80", "100.64.0.1:443", "[64:ff9b::a9fe:a9fe]:80", "169.254.169.254:80"} {
		if err := r.checkDial(ctx, "tcp", address, nil); err == nil {
			t.Errorf("checkDial(%s) = nil, want blocked", address)
		}
	}
	for _, address := range []string{"8.8.8.8:80", "[2606:4700::1111]:443", "[64:ff9b::808:808]:80"} {
		if err := r.checkDial(ctx, "tcp", address, nil); err != nil {
			t.Errorf("checkDial(%s) = %v, want allowed", address, err)
		}
	}
	if err := r.checkDial(ctx, "tcp", "not-an-address", nil); err == nil {
		t.Error("checkDial(not-an-address) = nil, want error")
	}

	allowed := URL(nil, AllowPrivate("rebind.example", "10.0.0.0/8")).(*urlRule)
	if err := allowed.checkDial(ctx, "tcp", "127.0.0.1:80", nil); err != nil {
		t.Errorf("allowed host: checkDial = %v, want allowed", err)
	}
	other := context.WithValue(context.Background(), dialHostKey{}, "other.example")
	if err := allowed.checkDial(other, "tcp", "127.0.0.1:80", nil); err == nil {
		t.Error("other host: checkDial = nil, want blocked")
	}
	if err := allowed.checkDial(other, "tcp", "10.1.2.3:80", nil); err != nil {
		t.Errorf("allowed prefix: checkDial = %v, want allowed", err)
	}
}

// TestDialHookSeesResolvedAddress dials a loopback httptest server by the name
// "localhost" and checks that the connection is refused unless localhost is
// allowed, which only works if the hook sees the resolved IP.
func TestDialHookSeesResolvedAddress(t *testing.T) {
	var hits atomic.Int32
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}), ReadHeaderTimeout: defaultURLTimeout}
	go func() { _ = srv.Serve(ln) }()
	defer func() { _ = srv.Close() }()
	_, port, _ := net.SplitHostPort(ln.Addr().String())

	r := URL(nil).(*urlRule)
	tr := r.transport(nil).(*http.Transport)
	if _, err := tr.DialContext(context.Background(), "tcp", net.JoinHostPort("localhost", port)); err == nil {
		t.Fatal("dial localhost succeeded, want blocked")
	}
	if hits.Load() != 0 {
		t.Fatalf("server got %d hits, want 0", hits.Load())
	}

	r = URL(nil, AllowPrivate("localhost")).(*urlRule)
	tr = r.transport(nil).(*http.Transport)
	conn, err := tr.DialContext(context.Background(), "tcp", net.JoinHostPort("localhost", port))
	if err != nil {
		t.Fatalf("dial localhost with localhost allowed: %v", err)
	}
	_ = conn.Close()
}
