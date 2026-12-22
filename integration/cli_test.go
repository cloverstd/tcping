//go:build integration

package integration

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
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
	run := func(t *testing.T, wantExit int, args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, args...)
		out, err := cmd.CombinedOutput()
		if ctx.Err() != nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != wantExit {
			t.Fatalf("%q: %v, want exit %d\n%s", args, err, wantExit, out)
		}
		if bytes.Contains(out, []byte("\033[")) {
			t.Fatalf("redirected output contains ANSI codes: %q", out)
		}
		return string(out)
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
