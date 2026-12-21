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

	tls     bool
	address string
}

func (t *Trace) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	var tlsTime string
	if t.tls {
		tlsTime = fmt.Sprintf(" tls=%s", t.TLSDuration)
	}
	return fmt.Sprintf("connect=%s%s request=%s wait_response=%s response_body=%s",
		t.ConnectDuration, tlsTime, t.WroteRequestDuration, t.WaitResponseDuration, t.BodyDuration)
}

func (t *Trace) finish(stats *ping.Stats, body time.Duration, meta bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	stats.DNSDuration = t.DNSDuration
	stats.Address = t.address
	if meta {
		// Snapshot the values so late callbacks cannot change the result.
		stats.Extra = &Trace{
			tls:                  t.tls,
			DNSDuration:          t.DNSDuration,
			ConnectDuration:      t.ConnectDuration,
			TLSDuration:          t.TLSDuration,
			WroteRequestDuration: t.WroteRequestDuration,
			WaitResponseDuration: t.WaitResponseDuration,
			BodyDuration:         body,
		}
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
			if connect.IsZero() {
				connect = time.Now()
			}
		},
		ConnectDone: func(network, addr string, err error) {
			t.mu.Lock()
			defer t.mu.Unlock()
			if !connected {
				t.ConnectDuration = time.Since(connect)
				t.address, _, _ = net.SplitHostPort(addr)
				connected = err == nil
			}
		},
		TLSHandshakeStart: func() {
			t.mu.Lock()
			defer t.mu.Unlock()
			handshake = time.Now()
			t.tls = true
		},
		TLSHandshakeDone: func(tls.ConnectionState, error) {
			t.mu.Lock()
			defer t.mu.Unlock()
			t.TLSDuration += time.Since(handshake)
		},
		GotConn: func(info httptrace.GotConnInfo) {
			t.mu.Lock()
			defer t.mu.Unlock()
			t.address, _, _ = net.SplitHostPort(info.Conn.RemoteAddr().String())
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
