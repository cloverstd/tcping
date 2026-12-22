package tcp_test

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cloverstd/tcping/ping"
	"github.com/cloverstd/tcping/ping/tcp"
)

func listen(t *testing.T, network, addr string) net.Listener {
	t.Helper()
	ln, err := net.Listen(network, addr)
	if err != nil {
		if network == "tcp6" {
			t.Skipf("IPv6 loopback unavailable: %v", err)
		}
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	return ln
}

func TestProbeClosesEachConnection(t *testing.T) {
	for network, addr := range map[string]string{"tcp4": "127.0.0.1:0", "tcp6": "[::1]:0"} {
		t.Run(network, func(t *testing.T) {
			ln := listen(t, network, addr)
			target := ln.Addr().(*net.TCPAddr)
			p := tcp.New(target.IP.String(), target.Port, &ping.Option{Network: network}, false)
			for i := 0; i < 3; i++ {
				stats := p.Ping(context.Background())
				if !stats.Connected || stats.Error != nil || stats.Address != target.String() {
					t.Fatalf("probe %d: %+v", i, stats)
				}
				conn, err := ln.Accept()
				if err != nil {
					t.Fatal(err)
				}
				conn.SetReadDeadline(time.Now().Add(2 * time.Second))
				_, err = conn.Read(make([]byte, 1))
				conn.Close()
				if err != io.EOF {
					t.Fatalf("client did not close connection: %v", err)
				}
			}
		})
	}
}

func TestConnectionRefused(t *testing.T) {
	ln := listen(t, "tcp4", "127.0.0.1:0")
	addr := ln.Addr().(*net.TCPAddr)
	ln.Close()
	p := tcp.New(addr.IP.String(), addr.Port, &ping.Option{}, false)
	if stats := p.Ping(context.Background()); stats.Connected || stats.Error == nil {
		t.Fatalf("expected connection refusal, got %+v", stats)
	}
}

func TestTLSMetadata(t *testing.T) {
	const host = "test.invalid"
	s := httptest.NewUnstartedServer(http.NotFoundHandler())
	s.TLS = &tls.Config{
		GetConfigForClient: func(info *tls.ClientHelloInfo) (*tls.Config, error) {
			if info.ServerName != host {
				t.Errorf("target IP override changed SNI to %q", info.ServerName)
			}
			return nil, nil
		},
	}
	s.StartTLS()
	defer s.Close()
	addr := s.Listener.Addr().(*net.TCPAddr)
	p := tcp.New(host, addr.Port, &ping.Option{TargetIP: addr.IP.String()}, true)
	stats := p.Ping(context.Background())
	if _, ok := stats.Extra.(tcp.Meta); !ok || !stats.Connected || !strings.Contains(stats.Extra.String(), "notAfter=") {
		t.Fatalf("missing TLS metadata: %+v", stats)
	}
	checkPhases(t, stats, "connect", "tls")
	if stats.Proxied || stats.Address != addr.String() || stats.DNSDuration != 0 || !stats.CertExpiry.Equal(s.Certificate().NotAfter) {
		t.Fatalf("unexpected pinned TLS result: %+v", stats)
	}
}

func TestTLSHandshakeTimeout(t *testing.T) {
	// This listener accepts the TCP handshake but never sends a TLS reply.
	ln := listen(t, "tcp4", "127.0.0.1:0")
	addr := ln.Addr().(*net.TCPAddr)
	p := tcp.New(addr.IP.String(), addr.Port, &ping.Option{Timeout: 100 * time.Millisecond}, true)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	stats := p.Ping(ctx)
	if !errors.Is(stats.Error, context.DeadlineExceeded) || stats.Connected || ctx.Err() != nil {
		t.Fatalf("probe did not respect its own timeout: %+v", stats)
	}
}

func TestTLSOnPlainTCP(t *testing.T) {
	ln := listen(t, "tcp4", "127.0.0.1:0")
	addr := ln.Addr().(*net.TCPAddr)
	go func() {
		if conn, err := ln.Accept(); err == nil {
			defer conn.Close()
			conn.Write([]byte("plain text"))
		}
	}()
	stats := tcp.New(addr.IP.String(), addr.Port, &ping.Option{}, true).Ping(context.Background())
	if !stats.Connected || stats.Error != nil || stats.Extra == nil || !strings.HasPrefix(stats.Extra.String(), "TLS handshake failed") {
		t.Fatalf("plain TCP should remain reachable: %+v", stats)
	}
}

func checkPhases(t *testing.T, stats *ping.Stats, phases ...string) {
	t.Helper()
	if len(stats.Phases) != len(phases) {
		t.Fatalf("got phases %v, want %v", stats.Phases, phases)
	}
	total := stats.DNSDuration
	for _, phase := range phases {
		d, ok := stats.Phases[phase]
		if !ok || d < 0 {
			t.Fatalf("missing or invalid %s in %v", phase, stats.Phases)
		}
		total += d
	}
	if total > stats.Duration {
		t.Fatalf("phases overlap: %v > %v", total, stats.Duration)
	}
}
