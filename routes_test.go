package main

import (
	"bufio"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloverstd/tcping/ping"
	"golang.org/x/net/dns/dnsmessage"
)

func TestInvalidProbeOptions(t *testing.T) {
	for _, args := range [][]string{
		{"--format", "csv", "localhost"},
		{"--dual-stack", "127.0.0.1"},
		{"--dual-stack", "--check", "localhost"},
		{"--dual-stack", "-4", "localhost"},
		{"--dual-stack", "-x", "http://localhost", "localhost"},
		{"--dual-stack", "--source-ip", "127.0.0.1", "localhost"},
		{"--compare-dns", "-D", "127.0.0.1", "localhost"},
		{"--compare-dns", "-D", "127.0.0.1", "-D", "127.0.0.1:53", "localhost"},
		{"--compare-direct", "localhost"},
		{"--direct", "-x", "http://localhost", "localhost"},
		{"--source-ip", "bad", "localhost"},
		{"--source-ip", "::ffff:0.0.0.0", "localhost"},
		{"--source-ip", "::%lo", "localhost"},
		{"--target-ip=", "localhost"},
		{"--interface=", "localhost"},
		{"--proxy=", "localhost"},
		{"--interface", "no-such-interface", "localhost"},
		{"--source-ip", "::1", "-4", "localhost"},
		{"--target-ip", "127.0.0.1", "-x", "http://localhost", "localhost"},
		{"--target-ip", "127.0.0.1", "-6", "localhost"},
		{"--target-ip", "hostname", "localhost"},
		{"--target-ip", "127.0.0.1", "-D", "127.0.0.1", "localhost"},
		{"--check", "--expect-status", "200", "localhost"},
		{"--check", "--expect-status", "200,foo", "http://localhost"},
		{"--max-time", "1s", "localhost"},
		{"--check", "--max-time", "0s", "localhost"},
		{"--check", "--cert-expire-days", "1", "http://localhost"},
		{"--check", "--cert-expire-days", "-1", "https://localhost"},
		{"-H", "X: test", "localhost"},
		{"-H", "bad", "http://localhost"},
		{"-H", "X: header\r\nY: a", "http://localhost"},
		{"--http2", "http://localhost"},
		{"--http3", "-x", "http://localhost", "https://localhost"},
		{"--http2", "--http3", "https://localhost"},
		{"--http-method", "POST", "ws://localhost"},
	} {
		if out, err := execute(args...); err == nil || strings.Contains(out, "probes sent") {
			t.Errorf("accepted %v: %q, %v", args, out, err)
		}
	}
}

func TestHealthChecks(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Ensure a measurable request even on low-resolution clocks.
		time.Sleep(25 * time.Millisecond)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer s.Close()
	for _, tc := range []struct {
		args []string
		kind string
	}{
		{nil, "status"},
		{[]string{"--expect-status", "200,204"}, ""},
		{[]string{"--expect-status", "204", "--max-time", "1ms"}, "max_time"},
	} {
		args := append([]string{"--check", "--format", "json", s.URL + "/health?secret=123"}, tc.args...)
		out, err := execute(args...)
		var result struct {
			Success bool
			Error   string
			Status  int
		}
		if json.Unmarshal([]byte(out), &result) != nil || strings.Contains(out, "secret") || result.Status != 204 ||
			result.Error != tc.kind || (err != nil) != (tc.kind != "") || result.Success != (err == nil) {
			t.Fatalf("%v: %s %v", args, out, err)
		}
	}
	p := checkPolicy{certDays: 14}
	sample := &ping.Stats{Connected: true, CertExpiry: time.Now().Add(15 * 24 * time.Hour)}
	if err := p.evaluate(sample); err != nil {
		t.Fatal(err)
	}
	sample.CertExpiry = time.Now().Add(13 * 24 * time.Hour)
	if err := p.evaluate(sample); err == nil {
		t.Fatal("short expiry accepted")
	}
}

func TestPinnedHostAndSource(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, _ := net.SplitHostPort(r.Host)
		remote, _, _ := net.SplitHostPort(r.RemoteAddr)
		if host != "origin.test" || remote != "127.0.0.1" || strings.Join(r.Header.Values("X-Probe"), ",") != "one,two" {
			t.Errorf("host=%q source=%q headers=%v", r.Host, remote, r.Header)
		}
	}))
	defer s.Close()
	_, port, _ := net.SplitHostPort(s.Listener.Addr().String())
	args := []string{"--check", "--direct", "--target-ip", "127.0.0.1", "-H", "X-Probe: one", "-H", "X-Probe: two", "http://origin.test:" + port}
	if out, err := execute(append(args, "--source-ip", "127.0.0.1")...); err != nil || out != "" {
		t.Fatal(out, err)
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	for _, iface := range ifaces {
		if ip, _, err := interfaceAddress(&iface, 4); err == nil && ip.Equal(net.IPv4(127, 0, 0, 1)) {
			if out, err := execute(append(args, "--interface", iface.Name)...); err != nil || out != "" {
				t.Fatal(out, err)
			}
			return
		}
	}
	t.Skip("IPv4 loopback interface not available")
}

func TestCompareDirectInParallel(t *testing.T) {
	// Both handlers must start before either sends its reply.
	arrived := make(chan struct{}, 2)
	var once sync.Once
	ready := make(chan struct{})
	server := func(proxy bool) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.IsAbs() != proxy {
				t.Errorf("wrong route %q", r.RequestURI)
			}
			arrived <- struct{}{}
			if len(arrived) == 2 {
				once.Do(func() { close(ready) })
			}
			select {
			case <-ready:
			case <-r.Context().Done():
			}
		}))
	}
	direct, proxy := server(false), server(true)
	defer direct.Close()
	defer proxy.Close()
	out, err := execute("--compare-direct", "-x", proxy.URL, "--format", "jsonl", "-c", "1", "-T", "3s", direct.URL)
	if err != nil {
		t.Fatal(err)
	}
	checkGroups(t, out, "proxy", "direct")
}

func checkGroups(t *testing.T, out string, first, second string) {
	t.Helper()
	seen := map[string]int{}
	s := bufio.NewScanner(strings.NewReader(out))
	for s.Scan() {
		var v struct {
			Type, Label      string
			Success, Proxied bool
			Sent, Successful int
		}
		if err := json.Unmarshal(s.Bytes(), &v); err != nil {
			t.Fatal(err, out)
		}
		seen[v.Label+"/"+v.Type]++
		if v.Type == "probe" && (!v.Success || v.Proxied != (v.Label == "proxy")) || v.Type == "summary" && (v.Sent != 1 || v.Successful != 1) {
			t.Fatal(out)
		}
	}
	for _, label := range []string{first, second} {
		if seen[label+"/probe"] != 1 || seen[label+"/summary"] != 1 {
			t.Fatal(out)
		}
	}
}

func TestDualStackSummary(t *testing.T) {
	s := httptest.NewServer(http.NotFoundHandler())
	defer s.Close()
	_, port, _ := net.SplitHostPort(s.Listener.Addr().String())
	out, err := execute("--dual-stack", "-c", "2", "-I", "1ms", "--format", "json", "localhost", port)
	var r []struct {
		Label            string
		Sent, Successful int
	}
	if err != nil || json.Unmarshal([]byte(out), &r) != nil || len(r) != 2 || r[0].Label != "IPv4" || r[1].Label != "IPv6" ||
		r[0].Sent != 2 || r[1].Sent != 2 || r[0].Successful != 2 {
		t.Fatal(err, out)
	}
}

func TestTCPConnectionTiming(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	_, port, _ := net.SplitHostPort(server.Listener.Addr().String())
	out, err := execute("-D", localDNS(t, 20*time.Millisecond), "-4", "-c", "1", "service.test.", port)
	if err != nil {
		t.Fatal(err)
	}
	line, _, _ := strings.Cut(out, "\n")
	_, timings, ok := strings.Cut(line, " connected - time=")
	if !ok || strings.Contains(out, "tls=") {
		t.Fatal(out)
	}
	total, rest, _ := strings.Cut(timings, " dns=")
	dns, connect, _ := strings.Cut(rest, " connect=")
	duration, err1 := time.ParseDuration(total)
	lookup, err2 := time.ParseDuration(dns)
	dial, err3 := time.ParseDuration(connect)
	if err1 != nil || err2 != nil || err3 != nil || lookup < 10*time.Millisecond || dial < 0 || lookup+dial > duration {
		t.Fatalf("invalid TCP phase timings: %s", out)
	}
	if !strings.Contains(out, "Average DNS = ") || !strings.Contains(out, "Average TCP connect = ") {
		t.Fatal(out)
	}
}

func TestCompareDNS(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	_, port, _ := net.SplitHostPort(server.Listener.Addr().String())
	a, b := localDNS(t, 0), localDNS(t, 0)
	out, err := execute("--compare-dns", "-D", a, "-D", b, "-4", "-c", "1", "--format", "jsonl", "service.test.", port)
	if err != nil {
		t.Fatal(err)
	}
	checkGroups(t, out, "DNS "+a, "DNS "+b)
}

func localDNS(t *testing.T, delay time.Duration) string {
	t.Helper()
	s, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 2048)
		for {
			n, client, err := s.ReadFrom(buf)
			if err != nil {
				return
			}
			var request dnsmessage.Message
			if err := request.Unpack(buf[:n]); err != nil || len(request.Questions) != 1 {
				t.Error("invalid DNS query")
				return
			}
			q := request.Questions[0]
			request.Response = true
			request.RecursionAvailable = true
			request.Additionals = nil
			if q.Type == dnsmessage.TypeA {
				request.Answers = []dnsmessage.Resource{{
					Header: dnsmessage.ResourceHeader{Name: q.Name, Type: q.Type, Class: q.Class},
					Body:   &dnsmessage.AResource{A: [4]byte{127, 0, 0, 1}},
				}}
			}
			response, err := request.Pack()
			if err != nil {
				t.Error(err)
				return
			}
			time.Sleep(delay)
			s.WriteTo(response, client)
		}
	}()
	t.Cleanup(func() { s.Close(); <-done })
	return s.LocalAddr().String()
}
