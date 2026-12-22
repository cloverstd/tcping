package http

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http/httptrace"
	"sync"
	"time"

	"github.com/cloverstd/tcping/ping"
)

// Trace collects timings for one request. Transport callbacks can overlap
// (dual-stack dialing) or run after Do returns (cancellation).
type Trace struct {
	mu sync.Mutex

	DNSDuration          time.Duration `json:"dns_duration"`
	ConnectDuration      time.Duration `json:"connect_duration"`
	TLSDuration          time.Duration `json:"tls_duration"`
	WroteRequestDuration time.Duration `json:"wrote_request_duration"`
	WaitResponseDuration time.Duration `json:"wait_response_duration"`
	BodyDuration         time.Duration `json:"body_duration"`

	ProxyTLSDuration          time.Duration
	TunnelDuration            time.Duration
	QUICDuration              time.Duration
	proxied, proxyTLS, tunnel bool
	quic                      bool
	tunnelStart               time.Time
	tls                       bool
	address                   string
}

func (t *Trace) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	connection := fmt.Sprintf("connect=%s", t.ConnectDuration)
	if t.quic {
		connection = fmt.Sprintf("quic=%s", t.QUICDuration)
	} else if t.proxied {
		connection = fmt.Sprintf("proxy_connect=%s", t.ConnectDuration)
		if t.ProxyTLSDuration > 0 {
			connection += fmt.Sprintf(" proxy_tls=%s", t.ProxyTLSDuration)
		}
		if t.TunnelDuration > 0 {
			connection += fmt.Sprintf(" tunnel=%s", t.TunnelDuration)
		}
	}
	if t.tls {
		connection += fmt.Sprintf(" tls=%s", t.TLSDuration)
	}
	return fmt.Sprintf("%s request=%s wait_response=%s response_body=%s",
		connection, t.WroteRequestDuration, t.WaitResponseDuration, t.BodyDuration)
}

func (t *Trace) finish(stats *ping.Stats, body time.Duration, meta bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	// Include a refused or interrupted tunnel even if TLS never started.
	t.finishTunnel()
	stats.DNSDuration = t.DNSDuration
	stats.Address = t.address
	connect := "connect"
	if stats.Proxied {
		connect = "proxy_connect"
	}
	stats.Phases = map[string]time.Duration{
		connect: t.ConnectDuration, "proxy_tls": t.ProxyTLSDuration, "tunnel": t.TunnelDuration,
		"tls": t.TLSDuration, "quic": t.QUICDuration, "request": t.WroteRequestDuration,
		"wait_response": t.WaitResponseDuration, "response_body": body,
	}
	for key, duration := range stats.Phases {
		if duration == 0 {
			delete(stats.Phases, key)
		}
	}
	if meta {
		// Snapshot the values so late callbacks cannot change the result.
		stats.Extra = &Trace{
			tls:                  t.tls,
			proxied:              stats.Proxied,
			quic:                 t.quic,
			ProxyTLSDuration:     t.ProxyTLSDuration,
			TunnelDuration:       t.TunnelDuration,
			QUICDuration:         t.QUICDuration,
			DNSDuration:          t.DNSDuration,
			ConnectDuration:      t.ConnectDuration,
			TLSDuration:          t.TLSDuration,
			WroteRequestDuration: t.WroteRequestDuration,
			WaitResponseDuration: t.WaitResponseDuration,
			BodyDuration:         body,
		}
	}
}

// The interval between connecting to the proxy (including its TLS)
// and the target handshake or first request is the tunnel setup.
// The caller holds t.mu.
func (t *Trace) finishTunnel() {
	if !t.tunnelStart.IsZero() {
		t.TunnelDuration = time.Since(t.tunnelStart)
		t.tunnelStart = time.Time{}
	}
}

func (t *Trace) WithTrace(ctx context.Context) context.Context {
	var dns, connect, handshake, request, wrote time.Time
	var connected bool
	return httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		DNSStart: func(httptrace.DNSStartInfo) {
			t.mu.Lock()
			defer t.mu.Unlock()
			dns = time.Now()
		},
		DNSDone: func(httptrace.DNSDoneInfo) {
			t.mu.Lock()
			defer t.mu.Unlock()
			t.DNSDuration = time.Since(dns)
		},
		ConnectStart: func(network, addr string) {
			t.mu.Lock()
			defer t.mu.Unlock()
			// A QUIC probe calls Resolver directly, so a custom DNS
			// dialer can also trigger Connect callbacks. Its socket
			// setup belongs to DNS timing, not a TCP handshake.
			if !t.quic && connect.IsZero() {
				connect = time.Now()
			}
		},
		ConnectDone: func(network, addr string, err error) {
			t.mu.Lock()
			defer t.mu.Unlock()
			if !t.quic && !connected {
				t.ConnectDuration = time.Since(connect)
				t.address, _, _ = net.SplitHostPort(addr)
				connected = err == nil
				if connected && t.tunnel && !t.proxyTLS {
					t.tunnelStart = time.Now()
				}
			}
		},
		TLSHandshakeStart: func() {
			t.mu.Lock()
			defer t.mu.Unlock()
			t.finishTunnel()
			handshake = time.Now()
			t.tls = !t.proxyTLS
		},
		TLSHandshakeDone: func(_ tls.ConnectionState, err error) {
			t.mu.Lock()
			defer t.mu.Unlock()
			if t.proxyTLS {
				t.ProxyTLSDuration = time.Since(handshake)
				t.proxyTLS = false
				if t.tunnel && err == nil {
					t.tunnelStart = time.Now()
				}
			} else {
				t.TLSDuration = time.Since(handshake)
			}
		},
		GotConn: func(info httptrace.GotConnInfo) {
			t.mu.Lock()
			defer t.mu.Unlock()
			t.address, _, _ = net.SplitHostPort(info.Conn.RemoteAddr().String())
			t.finishTunnel()
			request = time.Now()
		},
		WroteRequest: func(httptrace.WroteRequestInfo) {
			t.mu.Lock()
			defer t.mu.Unlock()
			wrote = time.Now()
			t.WroteRequestDuration = wrote.Sub(request)
		},
		GotFirstResponseByte: func() {
			t.mu.Lock()
			defer t.mu.Unlock()
			if !wrote.IsZero() {
				t.WaitResponseDuration = time.Since(wrote)
			}
		},
	})
}
