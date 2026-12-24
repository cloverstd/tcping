//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// Exercise the binary as users invoke it, including flag parsing, exit codes,
// stdout redirection and the signal handler. All servers use loopback.
func TestCLI(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "tcping")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	build := exec.Command("go", "build", "-buildvcs=false", "-ldflags", "-X main.version=test -X main.gitCommit=abc123", "-o", bin, "..")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	runWithEnv := func(t *testing.T, env []string, wantExit int, args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Env = append(os.Environ(), env...)
		out, err := cmd.CombinedOutput()
		if ctx.Err() != nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != wantExit {
			t.Fatalf("%q: %v, want exit %d\n%s", args, err, wantExit, out)
		}
		if bytes.Contains(out, []byte("\033[")) {
			t.Fatalf("redirected output contains ANSI codes: %q", out)
		}
		return string(out)
	}
	run := func(t *testing.T, wantExit int, args ...string) string {
		t.Helper()
		return runWithEnv(t, nil, wantExit, args...)
	}
	t.Run("version and invalid arguments", func(t *testing.T) {
		if got := run(t, 0, "-v"); got != "version: test\ngit: abc123\n" {
			t.Fatal(got)
		}
		if got := run(t, 1, "--check"); !strings.Contains(got, "target") {
			t.Fatal(got)
		}
		run(t, 0)
		run(t, 0, "--help")
		if got := run(t, 1, "localhost", "70000"); !strings.Contains(got, "invalid port") {
			t.Fatal(got)
		}
	})
	t.Run("TCP and quiet mode", func(t *testing.T) {
		server := httptest.NewServer(http.NotFoundHandler())
		defer server.Close()
		host, port, _ := net.SplitHostPort(server.Listener.Addr().String())
		if out := run(t, 0, "--check", host, port); out != "" {
			t.Fatalf("successful check should be silent: %q", out)
		}
		run(t, 1, "--check", server.URL)
		if out := run(t, 0, "-c", "1", host, port); !strings.Contains(out, " dns=0s connect=") {
			t.Fatal(out)
		}
		out := run(t, 0, "-4", "-c", "2", "-I", "5", "-q", host, port)
		if !strings.Contains(out, "2 successful, 0 failed.") || strings.Contains(out, "time=") {
			t.Fatal(out)
		}
		server.Close()
		run(t, 1, "--check", host, port)
		if out := run(t, 0, "-c", "1", host, port); !strings.Contains(out, "Failed(") || !strings.Contains(out, "0 successful, 1 failed.") {
			t.Fatal(out)
		}
	})
	t.Run("TCP through HTTP and HTTPS proxies", func(t *testing.T) {
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodConnect || r.RequestURI != r.Host {
				t.Errorf("unexpected proxy request %s %q, Host %q", r.Method, r.RequestURI, r.Host)
			}
			if r.Host != "target.invalid:443" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			w.WriteHeader(http.StatusOK)
		})
		proxy := httptest.NewServer(handler)
		defer proxy.Close()
		if out := run(t, 0, "--check", "target.invalid", "443", "-x", proxy.URL); out != "" {
			t.Fatalf("successful proxy check should be silent: %q", out)
		}
		out := run(t, 0, "-c", "1", "target.invalid", "443", "-x", proxy.URL)
		if !strings.Contains(out, " dns=0s proxy_connect=") || strings.Contains(out, " connect=") ||
			!strings.Contains(out, "Average proxy connect = ") || strings.Contains(out, "Average TCP connect = ") {
			t.Fatal(out)
		}
		// This address is reachable directly. Refusal must not trigger a direct retry.
		run(t, 1, "--check", proxy.Listener.Addr().String(), "-x", proxy.URL)

		secure := httptest.NewTLSServer(handler)
		defer secure.Close()
		args := []string{"--check", "-T", "5s", "target.invalid:443", "-x", secure.URL}
		if out := run(t, 1, args...); !strings.Contains(out, "certificate") {
			t.Fatalf("expected an untrusted proxy certificate error, got %q", out)
		}
		if runtime.GOOS == "linux" { // macOS and Windows use native trust stores.
			ca := filepath.Join(t.TempDir(), "proxy.pem")
			cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: secure.Certificate().Raw})
			if err := os.WriteFile(ca, cert, 0600); err != nil {
				t.Fatal(err)
			}
			runWithEnv(t, []string{"SSL_CERT_FILE=" + ca}, 0, args...)
		}
	})
	t.Run("TCP through SOCKS5 proxy", func(t *testing.T) {
		ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		defer wg.Wait()
		defer ln.Close()
		for exit, reply := range []byte{0, 5} { // success, connection refused
			ln.SetDeadline(time.Now().Add(5 * time.Second))
			wg.Go(func() { serveSOCKS5(t, ln, reply) })
			run(t, exit, "--check", "target.invalid", "443", "-x", "socks5://"+ln.Addr().String())
			wg.Wait()
		}
	})
	t.Run("IPv6", func(t *testing.T) {
		ln, err := net.Listen("tcp6", "[::1]:0")
		if err != nil {
			t.Skipf("IPv6 loopback unavailable: %v", err)
		}
		server := &http.Server{Handler: http.NotFoundHandler()}
		go server.Serve(ln)
		defer server.Close()
		_, port, _ := net.SplitHostPort(ln.Addr().String())
		run(t, 1, "--check", "-4", "::1", port)
		run(t, 1, "--check", "-4", "http://[::1]:"+port+"/")
		for _, args := range [][]string{
			{"::1", port}, {"[::1]", port}, {"[::1]:" + port}, {"http://[::1]:" + port + "/"},
		} {
			out := run(t, 0, append([]string{"-6", "-c", "1"}, args...)...)
			if !strings.Contains(out, "[::1]:"+port) || !strings.Contains(out, "1 successful, 0 failed.") {
				t.Fatal(out)
			}
		}
	})
	t.Run("HTTP headers and metadata", func(t *testing.T) {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "HEAD" || r.UserAgent() != "cli-test" || r.RequestURI != "/health?q=1" {
				t.Errorf("unexpected request %s %s %s", r.Method, r.UserAgent(), r.RequestURI)
			}
			w.WriteHeader(http.StatusNoContent)
		}))
		defer s.Close()
		out := run(t, 0, "-c", "1", "--meta", "--http-method", "HEAD", "--user-agent", "cli-test", s.URL+"/health?q=1")
		if !strings.Contains(out, "status=204") || !strings.Contains(out, "response_body=") {
			t.Fatal(out)
		}
	})
	t.Run("JSON health rules and certificate lifetime", func(t *testing.T) {
		s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Check") != "ok" {
				t.Error("missing header")
			}
			w.WriteHeader(http.StatusNoContent)
		}))
		s.EnableHTTP2 = true
		s.StartTLS()
		defer s.Close()
		if runtime.GOOS != "linux" {
			t.Skip("requires SSL_CERT_FILE")
		}
		ca := filepath.Join(t.TempDir(), "ca.pem")
		if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw}), 0600); err != nil {
			t.Fatal(err)
		}
		args := []string{"--direct", "-H", "X-Check: ok", "--check", "--format", "json", "--http2", s.URL + "/health?token=private"}
		for _, tc := range []struct {
			flags  []string
			exit   int
			reason string
		}{
			{nil, 1, "status"},
			{[]string{"--expect-status", "200,204", "--cert-expire-days", "1"}, 0, ""},
			{[]string{"--expect-status", "204", "--cert-expire-days", "106751"}, 1, "cert"},
			{[]string{"--expect-status", "204", "--max-time", "1ns"}, 1, "max_time"},
		} {
			out := runWithEnv(t, []string{"SSL_CERT_FILE=" + ca}, tc.exit, append(args, tc.flags...)...)
			var event struct {
				Success bool
				Error   string
				Status  int
				Proto   string `json:"http_version"`
			}
			if json.Unmarshal([]byte(out), &event) != nil || strings.Contains(out, "private") || event.Success != (tc.exit == 0) || event.Status != 204 || event.Error != tc.reason || event.Proto != "HTTP/2.0" {
				t.Fatalf("bad JSON check %q", out)
			}
		}
	})
	t.Run("direct options honor environment proxies", func(t *testing.T) {
		s := httptest.NewServer(http.NotFoundHandler())
		defer s.Close()
		_, port, _ := net.SplitHostPort(s.Listener.Addr().String())
		env := []string{"HTTP_PROXY=" + s.URL, "NO_PROXY=", "no_proxy="}
		// Only the IPv4 proxy should be contacted, even for an IPv6 origin.
		if got := runWithEnv(t, env, 0, "--source-ip", "127.0.0.1", "-c", "1", "http://[2001:db8::1]/"); !strings.Contains(got, "status=404") {
			t.Fatal(got)
		}
		args := []string{"--target-ip", "127.0.0.1", "-c", "1", "http://service.test:" + port}
		if got := runWithEnv(t, env, 1, args...); !strings.Contains(got, "--direct") {
			t.Fatal(got)
		}
		if got := runWithEnv(t, env, 0, append(args, "--direct")...); !strings.Contains(got, "status=404") {
			t.Fatal(got)
		}
	})
	t.Run("interrupt during first request", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("sending os.Interrupt is unsupported on Windows")
		}
		started := make(chan struct{}, 1)
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			started <- struct{}{}
			<-r.Context().Done()
		}))
		defer s.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, "-t", "-T", "1m", s.URL)
		var out bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &out
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		select {
		case <-started:
			if err := cmd.Process.Signal(os.Interrupt); err != nil {
				t.Error(err)
				cancel()
			}
		case <-ctx.Done():
			t.Error("server never received a request")
		}
		if err := cmd.Wait(); err != nil || !strings.Contains(out.String(), "0 probes sent.") {
			t.Fatalf("interrupt: %v\n%s", err, out.String())
		}
	})
}

func serveSOCKS5(t *testing.T, ln net.Listener, reply byte) {
	conn, err := ln.Accept()
	if err != nil {
		t.Error(err)
		return
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	// No authentication, then CONNECT by hostname to port 443.
	for _, step := range []struct{ request, response string }{
		{"\x05\x01\x00", "\x05\x00"},
		{"\x05\x01\x00\x03\x0etarget.invalid\x01\xbb", string([]byte{5, reply, 0, 1, 127, 0, 0, 1, 0, 80})},
	} {
		buf := make([]byte, len(step.request))
		if _, err := io.ReadFull(conn, buf); err != nil || string(buf) != step.request {
			t.Errorf("SOCKS5 got %q, %v, want %q", buf, err, step.request)
			return
		}
		if _, err := io.WriteString(conn, step.response); err != nil {
			t.Error(err)
			return
		}
	}
}
