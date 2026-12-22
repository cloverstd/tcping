package main

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestParseTarget(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"example.org"}, "tcp://example.org:80"},
		{[]string{"example.org:8080", "1234"}, "tcp://example.org:1234"},
		{[]string{"tcp://localhost:1234"}, "tcp://localhost:1234"},
		{[]string{"http://example.org/path?x=1"}, "http://example.org:80/path?x=1"},
		{[]string{"https://example.org"}, "https://example.org:443"},
		{[]string{"https://[::1]:8443/p", "443"}, "https://[::1]:443/p"},
		{[]string{"::1", "9201"}, "tcp://[::1]:9201"},
		{[]string{"[::1]"}, "tcp://[::1]:80"},
		{[]string{"[::1]:8080"}, "tcp://[::1]:8080"},
	} {
		if got, err := parseTarget(tc.args); err != nil || got.String() != tc.want {
			t.Errorf("parseTarget(%q) = %v, %v, want %s", tc.args, got, err, tc.want)
		}
	}
}

func execute(args ...string) (string, error) {
	var buf bytes.Buffer
	cmd := newCommand()
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return buf.String(), err
}

func TestInvalidArgs(t *testing.T) {
	for _, args := range [][]string{
		{"localhost", "80", "90"}, {"localhost", "0"}, {"localhost", "-1"},
		{"localhost:65536"}, {"http://"}, {"ftp://localhost"},
		{"-4", "-6", "localhost"}, {"-c", "-2", "localhost"}, {"-t", "-c", "2", "localhost"},
		{"-T", "0", "localhost"}, {"-I", "-1", "localhost"}, {"-I", "bad", "localhost"},
		{"--http-method", "bad method", "http://localhost"},
		{"-x", "not-a-url", "https://localhost"}, {"-x", "ftp://localhost", "localhost"},
		{"-x", "https://localhost:", "localhost"}, {"-x", "socks5://localhost:0", "localhost"},
		{"-x", "http://localhost:65536", "localhost"},
		{"-D", "[::1]:bad", "localhost"}, {"--check", "-t", "localhost"}, {"--check", "-c", "2", "localhost"},
	} {
		if out, err := execute(args...); err == nil || strings.Contains(out, "probes sent.") {
			t.Errorf("%q should fail before probing, got %q, %v", args, out, err)
		}
	}
}

func TestCommand(t *testing.T) {
	s := httptest.NewServer(http.NotFoundHandler())
	defer s.Close()
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"-v"}, "version: "},
		{[]string{"--help"}, "Usage:"},
		{[]string{"-4", "-c", "1", s.URL}, "status=404"},
		{[]string{"-6", "-c", "1", s.URL}, "0 successful, 1 failed."},
		{[]string{"-6", "-c", "1", s.Listener.Addr().String()}, "0 successful, 1 failed."},
		{[]string{"-x", s.URL, "-c", "1", "http://target.invalid/"}, "status=404"},
		{[]string{"target.invalid", "443", "-x", s.URL, "-c", "1"}, "CONNECT failed: 404"},
		{[]string{"-q", "-c", "2", "-I", "1", s.Listener.Addr().String()}, "2 successful, 0 failed."},
	} {
		if out, err := execute(tc.args...); err != nil || !strings.Contains(out, tc.want) {
			t.Errorf("%q returned %q, %v", tc.args, out, err)
		}
	}
}

func TestDNSAddress(t *testing.T) {
	for _, tc := range []struct{ server, want string }{
		{"127.0.0.1", "127.0.0.1:53"},
		{"127.0.0.1:5353", "127.0.0.1:5353"},
		{"::1", "[::1]:53"},
		{"[::1]", "[::1]:53"},
		{"[::1]:5353", "[::1]:5353"},
	} {
		if got, err := dnsAddress(tc.server); err != nil || got != tc.want {
			t.Errorf("dnsAddress(%q) = %q, %v, want %q", tc.server, got, err, tc.want)
		}
	}
	for _, server := range []string{"", "127.0.0.1:0", "[::1", "host:65536", "http://localhost"} {
		if _, err := dnsAddress(server); err == nil {
			t.Errorf("accepted invalid DNS server %q", server)
		}
	}
}

func TestCheck(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fail" {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer s.Close()
	if out, err := execute("--check", s.URL); err != nil || out != "" {
		t.Fatalf("successful check: %q, %v", out, err)
	}
	if out, err := execute("--check", s.URL+"/fail"); err == nil || !strings.Contains(out, "503") {
		t.Fatalf("expected failed check: %q, %v", out, err)
	}
	if _, err := execute("--check", "-6", s.URL); err == nil {
		t.Fatal("an IPv6-only probe must not fall back to IPv4")
	}
}

func TestResolverTCPFallback(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	resolver, err := newResolver([]string{ln.Addr().String()})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	conn, err := resolver.Dial(ctx, "tcp", "ignored")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if conn.RemoteAddr().Network() != "tcp" {
		t.Errorf("expected TCP DNS retry, got %v", conn.RemoteAddr())
	}
}
