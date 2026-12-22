package ping_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/cloverstd/tcping/ping"
)

type probeFunc func(context.Context) *ping.Stats

func (f probeFunc) Ping(ctx context.Context) *ping.Stats { return f(ctx) }

type value string

func (v value) String() string { return string(v) }

func TestPingerOutput(t *testing.T) {
	u, _ := url.Parse("https://user:secret@example.com")
	for _, tc := range []struct {
		name         string
		quiet, color bool
	}{
		{"plain", false, false},
		{"terminal", false, true},
		{"quiet", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			calls := 0
			p := ping.NewPinger(&buf, u, probeFunc(func(context.Context) *ping.Stats {
				calls++
				if calls == 2 {
					return &ping.Stats{Error: &url.Error{Err: context.DeadlineExceeded}, Duration: 3 * time.Millisecond}
				}
				return &ping.Stats{
					Connected: true, Duration: time.Millisecond,
					Meta:  map[string]fmt.Stringer{"status": value("200"), "bytes": value("10")},
					Extra: value("details"),
				}
			}), time.Millisecond, 2)
			p.Quiet, p.Color = tc.quiet, tc.color
			p.Ping()
			if tc.quiet && buf.Len() != 0 {
				t.Fatalf("quiet probe output: %q", buf.String())
			}
			p.Summarize()
			got := buf.String()
			if calls != 2 || strings.Contains(got, "secret") ||
				!strings.Contains(got, "1 successful, 1 failed.") ||
				!strings.Contains(got, "Minimum = 1ms, Maximum = 3ms, Average = 2ms") {
				t.Fatalf("bad summary: %q", got)
			}
			if !tc.quiet && (!strings.Contains(got, "bytes=10 status=200\n details") || !strings.Contains(got, "(timeout)")) {
				t.Fatalf("bad probe output: %q", got)
			}
			if strings.Contains(got, "\033[") != (tc.color && !tc.quiet) {
				t.Fatalf("unexpected color behavior: %q", got)
			}
		})
	}
}

func TestStopDuringFirstProbe(t *testing.T) {
	u, _ := url.Parse("tcp://localhost:80")
	var buf bytes.Buffer
	started := make(chan struct{})
	p := ping.NewPinger(&buf, u, probeFunc(func(ctx context.Context) *ping.Stats {
		close(started)
		<-ctx.Done()
		return &ping.Stats{Error: fmt.Errorf("interrupted: %w", ctx.Err())}
	}), time.Hour, 0)
	go p.Ping()
	<-started
	p.Stop()
	p.Stop()
	select {
	case <-p.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("Stop did not cancel the active probe")
	}
	p.Summarize()
	if !strings.Contains(buf.String(), "0 probes sent.") || !strings.Contains(buf.String(), "Minimum = 0s, Maximum = 0s, Average = 0s") {
		t.Fatalf("canceled probe was counted: %q", buf.String())
	}
}

func TestResult(t *testing.T) {
	r := ping.Result{Target: &ping.Target{Protocol: ping.TCP, Host: "::1", Port: 80}}
	if r.Avg() != 0 {
		t.Fatal("empty average should be zero")
	}
	r.Counter, r.SuccessCounter, r.TotalDuration = 3, 2, 3*time.Second
	if r.Failed() != 1 || r.Avg() != 1500*time.Millisecond || !strings.Contains(r.String(), "tcp://[::1]:80") {
		t.Fatal(r.String())
	}
}

func TestProtocols(t *testing.T) {
	for name, want := range map[string]ping.Protocol{"TCP": ping.TCP, "Http": ping.HTTP, "https": ping.HTTPS} {
		got, err := ping.NewProtocol(name)
		if err != nil || got != want || got.String() != strings.ToLower(name) {
			t.Errorf("NewProtocol(%q) = %v, %v", name, got, err)
		}
	}
	if _, err := ping.NewProtocol("udp"); err == nil {
		t.Fatal("accepted unsupported protocol")
	}
}

func TestProbeErrors(t *testing.T) {
	u, _ := url.Parse("tcp://localhost:80")
	for _, tc := range []struct {
		err  error
		want string
	}{
		{fmt.Errorf("request failed: %w", context.DeadlineExceeded), "timeout"},
		{&net.OpError{Op: "dial", Err: context.DeadlineExceeded}, "timeout"},
		{&net.OpError{Op: "dial", Err: &os.SyscallError{Syscall: "connect", Err: errors.New("refused")}}, "refused"},
		{&url.Error{Op: "Get", Err: errors.New("bad response")}, "bad response"},
	} {
		var buf bytes.Buffer
		p := ping.NewPinger(&buf, u, probeFunc(func(context.Context) *ping.Stats {
			return &ping.Stats{Error: tc.err}
		}), time.Second, 1)
		p.Ping()
		if !strings.Contains(buf.String(), "Failed("+tc.want+")") {
			t.Errorf("%v formatted as %q", tc.err, buf.String())
		}
	}
}

func TestPingerRunsOnce(t *testing.T) {
	u, _ := url.Parse("tcp://localhost:80")
	calls := 0
	p := ping.NewPinger(io.Discard, u, probeFunc(func(context.Context) *ping.Stats {
		calls++
		return &ping.Stats{Connected: true}
	}), time.Millisecond, 1)
	p.Ping()
	p.Ping()
	if calls != 1 {
		t.Fatalf("expected one probe, got %d", calls)
	}
}
