package http

import (
	"context"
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
)

func TestHTTPProbe(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.UserAgent() != "test-agent" || r.RequestURI != "/probe?q=1" {
			t.Errorf("unexpected request %s %s %s", r.Method, r.UserAgent(), r.RequestURI)
		}
		if !r.Close {
			t.Error("expected a new connection for each probe")
		}
		w.Header().Set("Location", "/must-not-follow")
		w.WriteHeader(http.StatusMovedPermanently)
		io.WriteString(w, "moved")
	}))
	defer s.Close()
	p, err := New("POST", s.URL+"/probe?q=1", &ping.Option{UA: "test-agent", Network: "tcp4"}, true)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		stats := p.Ping(context.Background())
		if !stats.Connected || stats.Error != nil || stats.Meta["status"] != Int(301) || stats.Meta["bytes"] != Int(5) {
			t.Fatalf("unexpected HTTP stats: %+v", stats)
		}
		if stats.Address != "127.0.0.1" || stats.Extra == nil || !strings.Contains(stats.Extra.String(), "response_body=") {
			t.Fatalf("unexpected trace: %+v", stats)
		}
	}
}

func TestHTTPSProbe(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer s.Close()
	p, err := New("", s.URL, &ping.Option{}, true)
	if err != nil {
		t.Fatal(err)
	}
	// Trust this test server's certificate only in the test client.
	p.client.Transport.(*http.Transport).TLSClientConfig = s.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	stats := p.Ping(context.Background())
	if !stats.Connected || stats.Meta["status"] != Int(204) || stats.Meta["bytes"] != nil || !strings.Contains(stats.Extra.String(), "tls=") {
		t.Fatalf("unexpected HTTPS stats: %+v", stats)
	}
}

func TestHTTPProxy(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.String() != "http://target.invalid/test" {
			t.Errorf("proxy got %q", r.URL)
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	defer proxy.Close()
	u, _ := url.Parse(proxy.URL)
	p, err := New("GET", "http://target.invalid/test", &ping.Option{Proxy: u}, false)
	if err != nil {
		t.Fatal(err)
	}
	stats := p.Ping(context.Background())
	if !stats.Connected || stats.Meta["status"] != Int(403) || stats.Extra != nil {
		t.Fatalf("expected 403 from proxy: %+v", stats)
	}
}

func TestHTTPBodyError(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "10")
		io.WriteString(w, "short")
	}))
	defer s.Close()
	p, err := New("GET", s.URL, &ping.Option{}, false)
	if err != nil {
		t.Fatal(err)
	}
	stats := p.Ping(context.Background())
	if stats.Connected || !errors.Is(stats.Error, io.ErrUnexpectedEOF) || stats.Meta["bytes"] != Int(5) {
		t.Fatalf("expected a truncated body: %+v", stats)
	}
}

func TestHTTPTimeout(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer s.Close()
	p, err := New("GET", s.URL, &ping.Option{Timeout: 100 * time.Millisecond}, true)
	if err != nil {
		t.Fatal(err)
	}
	stats := p.Ping(context.Background())
	if stats.Connected || !errors.Is(stats.Error, context.DeadlineExceeded) {
		t.Fatalf("expected HTTP timeout: %+v", stats)
	}
}

func TestTraceBodyDuration(t *testing.T) {
	trace := Trace{WaitResponseDuration: time.Millisecond, BodyDuration: 2 * time.Millisecond}
	if got := trace.String(); !strings.Contains(got, "wait_response=1ms response_body=2ms") {
		t.Fatal(got)
	}
}

func TestInvalidHTTPMethod(t *testing.T) {
	if _, err := New("bad method", "http://localhost", &ping.Option{}, false); err == nil {
		t.Fatal("invalid method was accepted")
	}
}

// A request timeout must also stop a handshake that never receives a reply.
func TestStalledHandshakeClosesSocket(t *testing.T) {
	for _, mode := range []string{"https", "socks5"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			addr := ln.Addr().String()
			op := &ping.Option{Timeout: time.Second}
			target := "https://" + addr
			if mode == "socks5" {
				op.Proxy = &url.URL{Scheme: "socks5", Host: addr}
				target = "http://example.invalid"
			}
			probe, err := New("GET", target, op, false)
			if err != nil {
				t.Fatal(err)
			}
			result := make(chan *ping.Stats, 1)
			go func() { result <- probe.Ping(t.Context()) }()

			if err := ln.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
				t.Fatal(err)
			}
			conn, err := ln.Accept()
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			select {
			case stats := <-result:
				if !errors.Is(stats.Error, context.DeadlineExceeded) {
					t.Fatalf("expected request timeout, got %v", stats.Error)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("probe did not return after its timeout")
			}
			if err := conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
				t.Fatal(err)
			}
			n, err := io.Copy(io.Discard, conn)
			if n == 0 || err != nil {
				t.Fatalf("expected a handshake followed by EOF, read %d bytes, err %v", n, err)
			}
		})
	}
}
