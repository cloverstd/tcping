package http

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloverstd/tcping/ping"
	"github.com/quic-go/quic-go/http3"
)

func TestVersionsAndHeaders(t *testing.T) {
	for _, version := range []string{"2", "3"} {
		t.Run(version, func(t *testing.T) {
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Proto != "HTTP/"+version+".0" || r.Host != "example.org" || r.TLS.ServerName != "example.com" ||
					r.UserAgent() != "override" || strings.Join(r.Header.Values("X-Trace"), ",") != "a,b" {
					t.Errorf("unexpected request %s %s %s %v", r.Proto, r.Host, r.TLS.ServerName, r.Header)
				}
				io.WriteString(w, "ok")
			})
			s := httptest.NewUnstartedServer(handler)
			s.EnableHTTP2 = true
			s.StartTLS()
			defer s.Close()
			_, port, _ := net.SplitHostPort(s.Listener.Addr().String())
			phase := "tls"
			if version == "3" {
				sock, err := net.ListenPacket("udp4", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				defer sock.Close()
				_, port, _ = net.SplitHostPort(sock.LocalAddr().String())
				srv := http3.Server{TLSConfig: http3.ConfigureTLSConfig(s.TLS), Handler: handler}
				done := make(chan error, 1)
				go func() { done <- srv.Serve(sock) }()
				defer func() {
					srv.Close()
					if err := <-done; err != nil && !errors.Is(err, http.ErrServerClosed) {
						t.Error(err)
					}
				}()
				phase = "quic"
			}
			op := &ping.Option{
				HTTPVersion: version, Direct: true, Timeout: 5 * time.Second,
				TargetIP: "127.0.0.1", SourceIP: net.ParseIP("127.0.0.1"), Network: "tcp4",
				Headers: http.Header{"Host": {"example.org"}, "X-Trace": {"a", "b"}, "User-Agent": {"override"}},
			}
			origin := "https://example.com:" + port
			if version == "3" {
				origin = "https://ＥXAMPLE.com:" + port
			}
			p, err := New("GET", origin, op, true)
			if err != nil {
				t.Fatal(err)
			}
			if failed := p.Ping(t.Context()); failed.Error == nil || failed.Connected {
				t.Fatal("accepted a certificate without a trusted root")
			}
			p, err = New("GET", origin, op, true)
			if err != nil {
				t.Fatal(err)
			}
			tr := p.client.Transport.(*http.Transport)
			if tr.TLSClientConfig == nil {
				tr.TLSClientConfig = &tls.Config{}
			}
			tr.TLSClientConfig.RootCAs = s.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
			var handshakes atomic.Int32
			verify := tr.TLSClientConfig.VerifyConnection
			tr.TLSClientConfig.VerifyConnection = func(cs tls.ConnectionState) error {
				handshakes.Add(1)
				if verify != nil {
					return verify(cs)
				}
				return nil
			}
			for i := 0; i < 2; i++ {
				stats := p.Ping(t.Context())
				if elapsed, measured := stats.Phases[phase]; !measured || elapsed < 0 || !stats.Connected || stats.Error != nil || stats.Address != "127.0.0.1" ||
					stats.Meta["protocol"] != protocol("HTTP/"+version+".0") || stats.Meta["bytes"] != Int(2) ||
					!stats.CertExpiry.Equal(s.Certificate().NotAfter) ||
					!strings.Contains(stats.Extra.String(), phase+"=") {
					t.Fatalf("unexpected stats: %+v", stats)
				}
			}
			if handshakes.Load() != 2 {
				t.Errorf("expected a new TLS connection on each probe, got %d", handshakes.Load())
			}
		})
	}
}

func TestHTTP2NoFallback(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("unexpected fallback request")
	}))
	defer s.Close()
	p, err := New("GET", s.URL, &ping.Option{HTTPVersion: "2"}, false)
	if err != nil {
		t.Fatal(err)
	}
	p.client.Transport.(*http.Transport).TLSClientConfig.RootCAs = s.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	if stats := p.Ping(t.Context()); stats.Error == nil || stats.Connected {
		t.Fatal("expected HTTP/2 negotiation failure")
	}
}

func TestQUICCancellation(t *testing.T) {
	sock, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer sock.Close()
	p, err := New("GET", "https://"+sock.LocalAddr().String(), &ping.Option{HTTPVersion: "3", Timeout: 100 * time.Millisecond}, true)
	if err != nil {
		t.Fatal(err)
	}
	if stats := p.Ping(t.Context()); !errors.Is(stats.Error, context.DeadlineExceeded) || stats.Connected {
		t.Fatalf("expected HTTP/3 timeout: %+v", stats)
	}
}

func TestWebSocket(t *testing.T) {
	if got := webSocketAccept("dGhlIHNhbXBsZSBub25jZQ=="); got != "s3pPLMBiTxaQ9kYGzzhZRbK+xOo=" {
		t.Fatalf("RFC 6455 accept mismatch %s", got)
	}
	for _, secure := range []bool{false, true} {
		s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "GET" || r.Header.Get("Upgrade") != "websocket" || r.Header.Get("Sec-WebSocket-Version") != "13" || r.Header.Get("X-Test") != "ok" {
				t.Error("invalid handshake request")
			}
			if r.URL.Path == "/refused" {
				w.WriteHeader(403)
				return
			}
			accept := webSocketAccept(r.Header.Get("Sec-WebSocket-Key"))
			if r.URL.Path == "/invalid" {
				accept = "bad"
			}
			protocol := "chat"
			if r.URL.Path == "/unsolicited" {
				protocol = "unsupported"
			}
			w.Header().Set("Connection", "Upgrade")
			w.Header().Set("Upgrade", "websocket")
			w.Header().Set("Sec-WebSocket-Accept", accept)
			w.Header().Set("Sec-WebSocket-Protocol", protocol)
			w.WriteHeader(http.StatusSwitchingProtocols)
		}))
		if secure {
			s.StartTLS()
		} else {
			s.Start()
		}
		defer s.Close()
		for _, path := range []string{"/valid", "/refused", "/invalid", "/unsolicited"} {
			op := &ping.Option{Headers: http.Header{"X-Test": {"ok"}, "Sec-Websocket-Protocol": {"chat"}}}
			p, err := New("GET", strings.Replace(s.URL, "http", "ws", 1)+path, op, true)
			if err != nil {
				t.Fatal(err)
			}
			if secure {
				p.client.Transport.(*http.Transport).TLSClientConfig = s.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
			}
			stats := p.Ping(t.Context())
			ok := path == "/valid"
			if stats.Connected != ok || (stats.Error == nil) != ok || (ok && (stats.Meta["status"] != Int(101) || stats.CertExpiry.IsZero() == secure)) {
				t.Fatalf("%s: %+v", path, stats)
			}
		}
	}
}

func TestInvalidProtocolOptions(t *testing.T) {
	for _, c := range []struct {
		method, target string
		op             ping.Option
	}{
		{"GET", "https://example.com", ping.Option{HTTPVersion: "3", Proxy: &url.URL{Scheme: "http", Host: "localhost"}}},
		{"GET", "http://example.com", ping.Option{HTTPVersion: "2"}},
		{"GET", "ws://localhost", ping.Option{HTTPVersion: "2"}},
		{"POST", "ws://localhost", ping.Option{}},
		{"GET", "ws://localhost", ping.Option{Headers: http.Header{"Sec-WebSocket-Key": {"bad"}}}},
		{"GET", "http://localhost", ping.Option{Headers: http.Header{"Bad Name": {"bad"}}}},
		{"GET", "http://localhost", ping.Option{Headers: http.Header{"X-Test": {"bad\n"}}}},
		{"GET", "http://localhost", ping.Option{Headers: http.Header{"Host": {"one", "two"}}}},
	} {
		if _, err := New(c.method, c.target, &c.op, false); err == nil {
			t.Errorf("accepted invalid options %+v", c)
		}
	}
}

func TestProxyPhases(t *testing.T) {
	// Terminate the inner TLS session on the hijacked CONNECT tunnel.
	origin := httptest.NewTLSServer(http.NotFoundHandler())
	defer origin.Close()
	proxy := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || r.Host != "example.com:443" {
			t.Errorf("unexpected CONNECT request %s %s", r.Method, r.Host)
			return
		}
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(5 * time.Second))
		fmt.Fprint(conn, "HTTP/1.1 200 Connection Established\r\n\r\n")
		inner := tls.Server(conn, origin.TLS)
		defer inner.Close()
		req, err := http.ReadRequest(bufio.NewReader(inner))
		if err != nil {
			t.Error(err)
			return
		}
		req.Body.Close()
		fmt.Fprint(inner, "HTTP/1.1 204 No Content\r\n\r\n")
	}))
	defer proxy.Close()
	proxyURL, _ := url.Parse(proxy.URL)
	p, err := New("GET", "https://example.com:443/", &ping.Option{Proxy: proxyURL, Timeout: 5 * time.Second}, true)
	if err != nil {
		t.Fatal(err)
	}
	p.client.Transport.(*http.Transport).TLSClientConfig = origin.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	s := p.Ping(t.Context())
	if s.Error != nil || !s.Connected || !s.Proxied || s.Meta["status"] != Int(204) {
		t.Fatalf("unexpected stats %+v", s)
	}
	for _, field := range []string{"proxy_connect", "proxy_tls", "tunnel", "tls"} {
		if _, ok := s.Phases[field]; !ok || !strings.Contains(s.Extra.String(), field+"=") {
			t.Fatalf("missing %s in %+v", field, s)
		}
	}
}

func TestZeroDurationPhases(t *testing.T) {
	trace := Trace{observed: observedPhases{connect: true, proxyTLS: true, tunnel: true}}
	stats := ping.Stats{Proxied: true}
	trace.finish(&stats, 0, true)
	if len(stats.Phases) != 3 {
		t.Fatalf("unexpected phases %v", stats.Phases)
	}
	for _, key := range []string{"proxy_connect", "proxy_tls", "tunnel"} {
		if d, ok := stats.Phases[key]; !ok || d != 0 || !strings.Contains(stats.Extra.String(), key+"=0s") {
			t.Fatalf("zero phase %s not retained: %+v", key, stats)
		}
	}
}

func TestQUICHost(t *testing.T) {
	for host, want := range map[string]string{
		"bücher.example":     "xn--bcher-kva.example",
		"BÜCHER.example":     "xn--bcher-kva.example",
		"probe_host.example": "probe_host.example",
		"fe80::1%eth0":       "fe80::1%eth0",
		"127.0.0.1":          "127.0.0.1",
	} {
		if got, err := quicHost(host); err != nil || got != want {
			t.Errorf("%q gave %q, %v", host, got, err)
		}
	}
}
