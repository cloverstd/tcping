package tcp_test

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/cloverstd/tcping/ping"
	"github.com/cloverstd/tcping/ping/tcp"
)

func TestProxyTunnelMetadata(t *testing.T) {
	target := httptest.NewTLSServer(http.NotFoundHandler())
	defer target.Close()
	done := make(chan error, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || r.Host != "[2001:db8::1]:443" ||
			r.Header.Get("Proxy-Authorization") != "Basic dXNlcjpwYXNz" || r.Header.Get("Authorization") != "" {
			t.Error("unexpected CONNECT destination or authentication headers")
			w.WriteHeader(http.StatusProxyAuthRequired)
			return
		}
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			done <- err
			return
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(5 * time.Second))
		if _, err = io.WriteString(conn, "HTTP/1.1 200 Connection established\r\n\r\n"); err == nil {
			err = tls.Server(conn, target.TLS).Handshake()
		}
		done <- err
	}))
	defer server.Close()
	u, _ := url.Parse(server.URL)
	u.User = url.UserPassword("user", "pass")
	op := &ping.Option{Proxy: u, Network: "tcp4"}
	stats := tcp.New("2001:db8::1", 443, op, true).Ping(t.Context())
	if _, ok := stats.Extra.(tcp.Meta); !ok || stats.Error != nil || !stats.Connected || stats.Address != u.Host {
		t.Fatalf("expected TLS metadata through the tunnel, got %+v", stats)
	}
	checkPhases(t, stats, "proxy_connect", "tunnel", "tls")
	if !stats.Proxied || !stats.CertExpiry.Equal(target.Certificate().NotAfter) ||
		!strings.Contains(stats.FormatMeta(), "proxy_connect=") || !strings.Contains(stats.FormatMeta(), "tunnel=") {
		t.Fatalf("missing proxy metadata: %+v", stats)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestStalledProxy(t *testing.T) {
	for _, scheme := range []string{"http", "https", "socks5"} {
		t.Run(scheme, func(t *testing.T) {
			t.Parallel()
			ln := listen(t, "tcp4", "127.0.0.1:0")
			op := &ping.Option{Proxy: &url.URL{Scheme: scheme, Host: ln.Addr().String()}, Timeout: 5 * time.Second}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			result := make(chan *ping.Stats, 1)
			go func() { result <- tcp.New("target.invalid", 443, op, false).Ping(ctx) }()
			ln.(*net.TCPListener).SetDeadline(time.Now().Add(5 * time.Second))
			conn, err := ln.Accept()
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			conn.SetReadDeadline(time.Now().Add(3 * time.Second))
			if _, err := conn.Read(make([]byte, 1)); err != nil {
				t.Fatal(err)
			}
			cancel()
			select {
			case stats := <-result:
				if stats.Connected || !errors.Is(stats.Error, context.Canceled) {
					t.Fatalf("expected cancellation, got %+v", stats)
				}
				if !stats.Proxied || stats.Address != ln.Addr().String() {
					t.Fatalf("missing proxy address: %+v", stats)
				}
				if scheme == "https" {
					checkPhases(t, stats, "proxy_connect", "proxy_tls")
				} else {
					checkPhases(t, stats, "proxy_connect", "tunnel")
				}
			case <-time.After(2 * time.Second):
				t.Fatal("cancellation left the proxy handshake running")
			}
			if _, err := io.Copy(io.Discard, conn); err != nil {
				t.Fatalf("proxy connection not closed cleanly: %v", err)
			}
		})
	}
}

func TestProxyRejectsOversizedResponse(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Padding", strings.Repeat("a", 70<<10))
	}))
	defer s.Close()
	u, _ := url.Parse(s.URL)
	stats := tcp.New("target.invalid", 80, &ping.Option{Proxy: u}, false).Ping(t.Context())
	if stats.Error == nil || stats.Connected {
		t.Fatalf("accepted oversized CONNECT response: %+v", stats)
	}
}

func TestSOCKS5SourceAddress(t *testing.T) {
	// Some systems require a configured alias to bind an alternate loopback IP.
	source := net.ParseIP("127.0.0.2")
	test, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: source})
	if err != nil {
		t.Skipf("alternate loopback unavailable: %v", err)
	}
	test.Close()
	ln := listen(t, "tcp4", "127.0.0.1:0")
	ln.(*net.TCPListener).SetDeadline(time.Now().Add(5 * time.Second))
	op := &ping.Option{
		Proxy:    &url.URL{Scheme: "socks5", Host: ln.Addr().String()},
		Network:  "tcp4",
		SourceIP: source,
	}
	result := make(chan *ping.Stats, 1)
	go func() { result <- tcp.New("target.invalid", 443, op, false).Ping(t.Context()) }()
	conn, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	if got := conn.RemoteAddr().(*net.TCPAddr).IP; !got.Equal(source) {
		t.Errorf("got source %s, want %s", got, source)
	}
	for _, step := range []struct{ request, response string }{
		{"\x05\x01\x00", "\x05\x00"},
		{"\x05\x01\x00\x03\x0etarget.invalid\x01\xbb", "\x05\x00\x00\x01\x7f\x00\x00\x01\x00P"},
	} {
		buf := make([]byte, len(step.request))
		if _, err := io.ReadFull(conn, buf); err != nil || string(buf) != step.request {
			t.Fatalf("unexpected SOCKS5 request %q, %v", buf, err)
		}
		if _, err := io.WriteString(conn, step.response); err != nil {
			t.Fatal(err)
		}
	}
	stats := <-result
	if !stats.Connected || stats.Error != nil || !stats.Proxied || stats.Address != ln.Addr().String() {
		t.Fatalf("unexpected SOCKS5 result: %+v", stats)
	}
	checkPhases(t, stats, "proxy_connect", "tunnel")
}
