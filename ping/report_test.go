package ping

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestMeasurements(t *testing.T) {
	var m measurements
	now := time.Unix(100, 0)
	for i, d := range []int{10, 14, -100, -200, 40, 42, -300} {
		s := &Stats{Connected: true, Duration: time.Duration(d) * time.Millisecond, DNSDuration: time.Duration(i) * time.Millisecond}
		if d < 0 {
			s.Connected, s.Error, s.Duration = false, context.DeadlineExceeded, -s.Duration
		}
		m.record(s, now.Add(time.Duration(i)*time.Second), true)
	}
	r := m.summary()
	if r.Sent != 7 || r.Failed != 3 || r.Successful != 4 || r.AverageDNS != 3 || r.Max != 300 ||
		r.Samples != 4 || *r.P50 != 14 || *r.P95 != 42 || *r.P99 != 42 || *r.Jitter != 3 {
		t.Fatalf("wrong latency summary: %+v", r)
	}
	if r.FailureStreak != 1 || r.MaxFailureStreak != 2 || r.LongestDowntime != 2000 ||
		r.Recoveries != 1 || r.LastRecovery != "1970-01-01T00:01:44Z" || r.Errors["timeout"] != 3 {
		t.Fatalf("wrong outage statistics: %+v", r)
	}
}

func TestConnectionAverages(t *testing.T) {
	var m measurements
	// A failed lookup must not introduce a zero into the connection average.
	m.record(&Stats{Error: &net.DNSError{}, DNSDuration: 90 * time.Millisecond, Duration: 90 * time.Millisecond}, time.Time{}, false)
	if r := m.summary(); r.AverageConnect != nil || r.AverageProxyConnect != nil {
		t.Fatalf("unexpected connection on DNS failure: %+v", r)
	}
	m.record(&Stats{Connected: true, Duration: 15 * time.Millisecond, DNSDuration: 3 * time.Millisecond,
		Phases: map[string]time.Duration{"connect": 2 * time.Millisecond, "tls": 10 * time.Millisecond}}, time.Time{}, false)
	m.record(&Stats{Error: syscall.ECONNREFUSED, Phases: map[string]time.Duration{"connect": 0}}, time.Time{}, false)
	r := m.summary()
	if r.AverageDNS != 31 || r.Average != 35 || r.AverageConnect == nil || *r.AverageConnect != 1 || r.AverageProxyConnect != nil {
		t.Fatalf("wrong connection summary: %+v", r)
	}
}

func TestRollingWindow(t *testing.T) {
	var m measurements
	for i := 1; i <= sampleLimit; i++ {
		m.record(&Stats{Connected: true, Duration: time.Duration(i) * time.Millisecond}, time.Time{}, true)
	}
	for range sampleLimit {
		m.record(&Stats{Error: &net.DNSError{IsNotFound: true}}, time.Time{}, true)
		m.record(&Stats{Connected: true, Duration: time.Millisecond}, time.Time{}, true)
	}
	r := m.summary()
	if r.Samples != sampleLimit || r.Sent != 3*sampleLimit || *r.P99 != 1 || r.Max != sampleLimit || r.Errors["dns"] != sampleLimit {
		t.Fatalf("wrong window: %+v", r)
	}
}

func TestErrorCategories(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{nil, "disconnected"},
		{&net.DNSError{IsTimeout: true}, "dns_timeout"},
		{&net.OpError{Op: "socks connect", Err: errors.New("refused by policy")}, "proxy"},
		{fmt.Errorf("proxy CONNECT failed: 407"), "proxy"},
		{&url.Error{URL: "https://socks.example.org", Err: io.ErrUnexpectedEOF}, "other"},
		{&net.OpError{Op: "dial", Err: syscall.ECONNRESET}, "reset"},
		{syscall.ENETUNREACH, "unreachable"},
	} {
		if got := errorKind(tc.err); got != tc.want {
			t.Errorf("errorKind(%v) = %s, want %s", tc.err, got, tc.want)
		}
	}
}

type field string

func (f field) String() string { return string(f) }

func TestJSONLines(t *testing.T) {
	u, _ := url.Parse("https://secret:secret@example.com:443/path?token=secret#secret")
	var b bytes.Buffer
	p := NewPinger(&b, u, nil, 0, 2)
	p.Format, p.Label, p.Color = "jsonl", "IPv6", true
	p.logStats(&Stats{Connected: true, Duration: 250 * time.Microsecond, Proxied: true, Address: "::1",
		Phases: map[string]time.Duration{"proxy_connect": 50 * time.Microsecond, "tunnel": 100 * time.Microsecond}, CertExpiry: time.Unix(100, 0),
		Meta:  map[string]fmt.Stringer{"status": field("200"), "bytes": field("15"), "protocol": field("HTTP/2.0")},
		Extra: field("secret")})
	p.logStats(&Stats{Error: &url.Error{URL: u.String(), Err: fmt.Errorf("secret %w", syscall.ECONNREFUSED)}})
	p.Summarize()
	if strings.Contains(b.String(), "secret") || strings.Contains(b.String(), "\x1b") || !strings.Contains(u.String(), "secret") {
		t.Fatal("secret, terminal escape, or original URL changed", b.String())
	}
	lines := strings.Split(strings.TrimSpace(b.String()), "\n")
	if len(lines) != 3 {
		t.Fatal(b.String())
	}
	var event probeEvent
	if err := json.Unmarshal([]byte(lines[0]), &event); err != nil || event.Type != "probe" || event.Timestamp.IsZero() ||
		event.Label != "IPv6" || event.Target != "https://example.com:443/path" || event.Protocol != "https" ||
		event.HTTPVersion != "HTTP/2.0" || event.Status != 200 || event.Bytes != 15 || event.Duration != 0.25 ||
		!event.Success || !event.Proxied || event.Address != "::1" || event.Phases["tunnel"] != 0.1 ||
		event.CertExpiry != "1970-01-01T00:01:40Z" {
		t.Fatal(err, lines[0])
	}
	var failure probeEvent
	if err := json.Unmarshal([]byte(lines[1]), &failure); err != nil || failure.Success || failure.Error != "refused" {
		t.Fatal(err, lines[1])
	}
	var r summary
	if err := json.Unmarshal([]byte(lines[2]), &r); err != nil || r.Type != "summary" || r.Label != "IPv6" ||
		r.AverageProxyConnect == nil || *r.AverageProxyConnect != 0.05 || r.AverageConnect != nil ||
		r.Sent != 2 || r.SuccessRate != 50 || r.Errors["refused"] != 1 || *r.P50 != 0.25 || r.Jitter != nil {
		t.Fatal(err, lines[2])
	}
}

func TestGroupedJSONAndQuiet(t *testing.T) {
	u, _ := url.Parse("tcp://example.com:443")
	var b bytes.Buffer
	a, b2 := NewPinger(&b, u, nil, 0, 0), NewPinger(&b, u, nil, 0, 0)
	a.Format, a.Label = "json", "IPv4"
	b2.Format, b2.Label = "json", "IPv6"
	b2.logStats(&Stats{Error: context.DeadlineExceeded})
	if err := WriteSummaries(&b, []*Pinger{a, b2}); err != nil {
		t.Fatal(err)
	}
	var groups []summary
	if err := json.Unmarshal(b.Bytes(), &groups); err != nil || len(groups) != 2 || groups[0].Label != "IPv4" ||
		groups[0].Sent != 0 || groups[1].Label != "IPv6" || groups[1].Failed != 1 || groups[1].P50 != nil {
		t.Fatal(err, b.String())
	}
	for _, format := range []string{"json", "jsonl"} {
		b.Reset()
		p := NewPinger(&b, u, nil, 0, 1)
		p.Quiet, p.Format = true, format
		p.logStats(&Stats{Connected: true})
		p.Summarize()
		var r summary
		if err := json.Unmarshal(b.Bytes(), &r); err != nil || r.SuccessRate != 100 || r.Samples != 1 || r.P50 == nil {
			t.Fatal(err, b.String())
		}
	}
}

func TestCheckEvent(t *testing.T) {
	u, _ := url.Parse("https://example.com/?secret")
	var b bytes.Buffer
	policy := &CheckError{Kind: "status", Err: errors.New("secret")}
	if err := WriteCheck(&b, "json", u, &Stats{Connected: true}, policy); err != nil {
		t.Fatal(err)
	}
	var e probeEvent
	if err := json.Unmarshal(b.Bytes(), &e); err != nil || e.Type != "check" || e.Port != 443 || !e.Connected || e.Success || e.Error != "status" || strings.Contains(b.String(), "secret") {
		t.Fatal(err, b.String())
	}
}

func TestDetailedOutput(t *testing.T) {
	u, _ := url.Parse("https://user:secret@example.com/path?secret")
	var b bytes.Buffer
	p := NewPinger(&b, u, nil, 0, 0)
	p.Timestamp, p.Detailed, p.Label = true, true, "IPv4"
	p.logStats(&Stats{Error: fmt.Errorf("wrapped: %w", &url.Error{URL: u.String(), Err: context.DeadlineExceeded})})
	p.Summarize()
	if _, err := time.Parse(time.RFC3339Nano, strings.Fields(b.String())[0]); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"[IPv4] Ping", "Failed(timeout)", "P95 = n/a", "Jitter = n/a", "timeout=1"} {
		if !strings.Contains(b.String(), want) || strings.Contains(b.String(), "secret") {
			t.Fatal(b.String())
		}
	}
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestWriteFailure(t *testing.T) {
	u, _ := url.Parse("tcp://localhost:80")
	p := NewPinger(brokenWriter{}, u, nil, 0, 0)
	p.Format = "jsonl"
	p.logStats(&Stats{Connected: true})
	if err := WriteSummaries(io.Discard, []*Pinger{p}); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("write failure was lost: %v", err)
	}
}
