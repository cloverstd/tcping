package ping

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

// SafeTarget drops credentials, query parameters and fragments from output.
// Keep the original URL intact for the actual request.
func SafeTarget(u *url.URL) string {
	clean := *u
	clean.User = nil
	clean.RawQuery, clean.Fragment, clean.RawFragment = "", "", ""
	clean.ForceQuery = false
	return clean.String()
}

func millis(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

func millisPtr(d time.Duration) *float64 {
	v := millis(d)
	return &v
}

type summary struct {
	Type        string  `json:"type"`
	Label       string  `json:"label,omitempty"`
	Target      string  `json:"target"`
	Sent        int     `json:"sent"`
	Successful  int     `json:"successful"`
	Failed      int     `json:"failed"`
	SuccessRate float64 `json:"success_rate"`
	Min         float64 `json:"min_ms"`
	Max         float64 `json:"max_ms"`
	Average     float64 `json:"avg_ms"`

	AverageDNS          float64  `json:"avg_dns_ms"`
	AverageConnect      *float64 `json:"avg_connect_ms,omitempty"`
	AverageProxyConnect *float64 `json:"avg_proxy_connect_ms,omitempty"`

	Samples          int            `json:"samples"`
	P50              *float64       `json:"p50_ms"`
	P95              *float64       `json:"p95_ms"`
	P99              *float64       `json:"p99_ms"`
	Jitter           *float64       `json:"jitter_ms"`
	FailureStreak    int            `json:"failure_streak"`
	MaxFailureStreak int            `json:"max_failure_streak"`
	LongestDowntime  float64        `json:"longest_downtime_ms"`
	Recoveries       int            `json:"recoveries"`
	LastRecovery     string         `json:"last_recovery,omitempty"`
	Errors           map[string]int `json:"errors,omitempty"`
}

type probeEvent struct {
	Type        string             `json:"type"`
	Timestamp   time.Time          `json:"timestamp"`
	Label       string             `json:"label,omitempty"`
	Target      string             `json:"target"`
	Host        string             `json:"host"`
	Port        int                `json:"port"`
	Protocol    string             `json:"protocol"`
	HTTPVersion string             `json:"http_version,omitempty"`
	Address     string             `json:"address"`
	Proxied     bool               `json:"proxied"`
	Connected   bool               `json:"connected"`
	Success     bool               `json:"success"`
	Duration    float64            `json:"duration_ms"`
	DNS         float64            `json:"dns_ms"`
	Phases      map[string]float64 `json:"phases_ms,omitempty"`
	Status      int                `json:"status,omitempty"`
	Bytes       int64              `json:"bytes,omitempty"`
	CertExpiry  string             `json:"cert_expiry,omitempty"`
	Error       string             `json:"error,omitempty"`
}

func event(u *url.URL, s *Stats, now time.Time) probeEvent {
	port, _ := strconv.Atoi(u.Port())
	if u.Port() == "" {
		switch u.Scheme {
		case "https", "wss":
			port = 443
		case "http", "ws", "tcp":
			port = 80
		}
	}
	r := probeEvent{
		Type: "probe", Timestamp: now.UTC(), Target: SafeTarget(u), Host: u.Hostname(), Port: port,
		Protocol: u.Scheme, Address: s.Address, Proxied: s.Proxied,
		Connected: s.Connected, Success: s.Connected && s.Error == nil,
		Duration: millis(s.Duration), DNS: millis(s.DNSDuration),
	}
	if !r.Success {
		r.Error = errorKind(s.Error)
	}
	if v := s.Meta["status"]; v != nil {
		r.Status, _ = strconv.Atoi(v.String())
	}
	if v := s.Meta["bytes"]; v != nil {
		r.Bytes, _ = strconv.ParseInt(v.String(), 10, 64)
	}
	if v := s.Meta["protocol"]; v != nil {
		r.HTTPVersion = v.String()
	}
	if !s.CertExpiry.IsZero() {
		r.CertExpiry = s.CertExpiry.UTC().Format(time.RFC3339)
	}
	if len(s.Phases) > 0 {
		r.Phases = make(map[string]float64, len(s.Phases))
		for key, d := range s.Phases {
			r.Phases[key] = millis(d)
		}
	}
	return r
}

// CheckError identifies an unmet health policy after a successful connection.
type CheckError struct {
	Kind string
	Err  error
}

func (e *CheckError) Error() string { return e.Err.Error() }
func (e *CheckError) Unwrap() error { return e.Err }

// WriteCheck emits one machine-readable check. Text checks stay silent.
func WriteCheck(out io.Writer, format string, u *url.URL, s *Stats, checkErr error) error {
	if format != "json" && format != "jsonl" {
		return nil
	}
	r := event(u, s, time.Now())
	r.Type = "check"
	if checkErr != nil && r.Success {
		r.Success = false
		r.Error = "check"
		var policy *CheckError
		if errors.As(checkErr, &policy) {
			r.Error = policy.Kind
		}
	}
	return json.NewEncoder(out).Encode(r)
}

func (p *Pinger) logStats(s *Stats) {
	now := time.Now()
	p.counts.record(s, now, p.Detailed || p.Format == "json" || p.Format == "jsonl")
	if p.Quiet || p.Format == "json" {
		return
	}
	if p.Format == "jsonl" {
		r := event(p.url, s, now)
		r.Label = p.Label
		p.writeErr = json.NewEncoder(p.out).Encode(r)
		return
	}

	// Write each probe atomically when sharing a synchronized writer.
	var b strings.Builder
	if p.Timestamp {
		b.WriteString(now.UTC().Format(time.RFC3339Nano) + " ")
	}
	if p.Label != "" {
		fmt.Fprintf(&b, "[%s] ", p.Label)
	}
	status := "Failed"
	if s.Connected && s.Error == nil {
		status = "connected"
	} else if p.Color {
		status = "\033[31mFailed\033[0m"
	}
	if s.Error != nil {
		status += "(" + formatError(s.Error) + ")"
	}
	fmt.Fprintf(&b, "Ping %s(%s) %s - time=%s dns=%s", SafeTarget(p.url), s.Address, status, s.Duration, s.DNSDuration)
	if len(s.Meta) > 0 {
		fmt.Fprintf(&b, " %s", s.FormatMeta())
	}
	b.WriteByte('\n')
	if s.Extra != nil {
		fmt.Fprintf(&b, " %s\n", strings.TrimSpace(s.Extra.String()))
	}
	_, p.writeErr = io.WriteString(p.out, b.String())
}

func formatError(err error) string {
	var op *net.OpError
	var urlErr *url.Error
	var netErr net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return "timeout"
	case errors.As(err, &urlErr):
		return formatError(urlErr.Err)
	case errors.As(err, &op):
		if sysErr, ok := op.Err.(*os.SyscallError); ok {
			return sysErr.Err.Error()
		}
	}
	return err.Error()
}

// Summarize prints the result of one completed run.
func (p *Pinger) Summarize() {
	_ = WriteSummaries(p.out, []*Pinger{p})
}

// WriteSummaries writes completed runs in configuration order. Multiple
// groups in JSON mode form a single document, unlike the JSON Lines stream.
func WriteSummaries(out io.Writer, groups []*Pinger) error {
	var results []summary
	for _, p := range groups {
		if p.writeErr != nil {
			return p.writeErr
		}
		r := p.counts.summary()
		r.Target, r.Label = SafeTarget(p.url), p.Label
		switch p.Format {
		case "json":
			results = append(results, r)
		case "jsonl":
			if err := json.NewEncoder(out).Encode(r); err != nil {
				return err
			}
		default:
			if err := p.writeText(out, r); err != nil {
				return err
			}
		}
	}
	if len(results) == 1 {
		return json.NewEncoder(out).Encode(results[0])
	}
	if len(results) > 1 {
		return json.NewEncoder(out).Encode(results)
	}
	return nil
}

func displayMS(v *float64) string {
	if v == nil {
		return "n/a"
	}
	return strconv.FormatFloat(*v, 'f', -1, 64) + "ms"
}

func (p *Pinger) writeText(out io.Writer, r summary) error {
	const tpl = `
Ping statistics %s
	%d probes sent.
	%d successful, %d failed.
Approximate trip times:
	Minimum = %s, Maximum = %s, Average = %s
`
	var b strings.Builder
	target := r.Target
	if r.Label != "" {
		target = "[" + r.Label + "] " + target
	}
	fmt.Fprintf(&b, tpl, target, r.Sent, r.Successful, r.Failed, p.counts.min, p.counts.max, p.counts.average())
	if p.Detailed || p.url.Scheme == "tcp" {
		if p.Detailed {
			fmt.Fprintf(&b, "Network quality:\n\tSuccess = %.2f%%, ", r.SuccessRate)
		} else {
			b.WriteByte('\t')
		}
		fmt.Fprintf(&b, "Average DNS = %s", displayMS(&r.AverageDNS))
		if r.AverageConnect != nil {
			fmt.Fprintf(&b, ", Average TCP connect = %s", displayMS(r.AverageConnect))
		}
		if r.AverageProxyConnect != nil {
			fmt.Fprintf(&b, ", Average proxy connect = %s", displayMS(r.AverageProxyConnect))
		}
		b.WriteByte('\n')
	}
	if p.Detailed {
		fmt.Fprintf(&b, "\tLast %d successes: P50 = %s, P95 = %s, P99 = %s\n", r.Samples, displayMS(r.P50), displayMS(r.P95), displayMS(r.P99))
		fmt.Fprintf(&b, "\tJitter = %s, Failure streak = %d (max %d)\n", displayMS(r.Jitter), r.FailureStreak, r.MaxFailureStreak)
		fmt.Fprintf(&b, "\tLongest downtime = %s, Recoveries = %d", displayMS(&r.LongestDowntime), r.Recoveries)
		if r.LastRecovery != "" {
			fmt.Fprintf(&b, ", Last recovery = %s", r.LastRecovery)
		}
		b.WriteByte('\n')
		if len(r.Errors) > 0 {
			b.WriteString("\tErrors:")
			for _, k := range slices.Sorted(maps.Keys(r.Errors)) {
				fmt.Fprintf(&b, " %s=%d", k, r.Errors[k])
			}
			b.WriteByte('\n')
		}
	}
	_, err := io.WriteString(out, b.String())
	return err
}
