package ping

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"slices"
	"strings"
	"syscall"
	"time"
)

// Keep memory bounded even for an unbounded -t run. Only percentiles use
// this rolling window. Other statistics cover all completed probes.
const sampleLimit = 4096

// Count only observed attempts. A DNS failure has no connect phase, while
// a measured zero on a coarse clock is a valid sample.
type phaseAverage struct {
	total time.Duration
	count int
}

func (a *phaseAverage) record(phases map[string]time.Duration, name string) {
	if d, ok := phases[name]; ok {
		a.total += d
		a.count++
	}
}

func (a phaseAverage) millis() *float64 {
	if a.count == 0 {
		return nil
	}
	return millisPtr(a.total / time.Duration(a.count))
}

type measurements struct {
	sent, failed              int
	min, max, total, totalDNS time.Duration
	connect, proxyConnect     phaseAverage

	samples        []time.Duration
	prev, deltaSum time.Duration
	pairs          int

	streak, maxStreak, recoveries int
	downSince, lastRecovery       time.Time
	longestDown                   time.Duration
	errors                        map[string]int
}

func (m *measurements) record(s *Stats, now time.Time, detailed bool) {
	if m.sent == 0 || s.Duration < m.min {
		m.min = s.Duration
	}
	m.max = max(m.max, s.Duration)
	m.total += s.Duration
	m.totalDNS += s.DNSDuration
	m.connect.record(s.Phases, "connect")
	m.proxyConnect.record(s.Phases, "proxy_connect")
	m.sent++
	ok := s.Error == nil && s.Connected
	if !ok {
		m.failed++
	}
	if !detailed {
		return
	}

	if !ok && m.streak == 0 {
		m.downSince = now
	}
	if !ok || m.streak > 0 {
		// Count an outage from observing the first failure to observing
		// recovery, or to the last failed probe if still down.
		m.longestDown = max(m.longestDown, now.Sub(m.downSince))
	}
	if !ok {
		m.streak++
		m.maxStreak = max(m.maxStreak, m.streak)
		if m.errors == nil {
			m.errors = make(map[string]int)
		}
		m.errors[errorKind(s.Error)]++
		return
	}
	if m.streak > 0 {
		m.streak = 0
		m.recoveries++
		m.lastRecovery = now
	} else if len(m.samples) > 0 {
		// Jitter is the mean absolute difference between consecutive
		// successful probes. Do not compare across an outage.
		m.deltaSum += (s.Duration - m.prev).Abs()
		m.pairs++
	}
	m.prev = s.Duration
	if len(m.samples) < sampleLimit {
		m.samples = append(m.samples, s.Duration)
	} else {
		m.samples[(m.sent-m.failed-1)%sampleLimit] = s.Duration
	}
}

func (m *measurements) average() time.Duration {
	if m.sent == 0 {
		return 0
	}
	return m.total / time.Duration(m.sent)
}

// nearestRank returns an observed sample rather than interpolating.
func nearestRank(sorted []time.Duration, percent int) time.Duration {
	return sorted[(len(sorted)*percent+99)/100-1]
}

func (m *measurements) summary() summary {
	r := summary{
		Type: "summary", Sent: m.sent, Successful: m.sent - m.failed, Failed: m.failed,
		Min: millis(m.min), Max: millis(m.max), Average: millis(m.average()),
		AverageConnect: m.connect.millis(), AverageProxyConnect: m.proxyConnect.millis(),
		Samples: len(m.samples), FailureStreak: m.streak, MaxFailureStreak: m.maxStreak,
		LongestDowntime: millis(m.longestDown), Recoveries: m.recoveries, Errors: m.errors,
	}
	if m.sent > 0 {
		r.SuccessRate = 100 * float64(r.Successful) / float64(m.sent)
		r.AverageDNS = millis(m.totalDNS / time.Duration(m.sent))
	}
	if len(m.samples) > 0 {
		sorted := slices.Clone(m.samples)
		slices.Sort(sorted)
		r.P50 = millisPtr(nearestRank(sorted, 50))
		r.P95 = millisPtr(nearestRank(sorted, 95))
		r.P99 = millisPtr(nearestRank(sorted, 99))
	}
	if m.pairs > 0 {
		r.Jitter = millisPtr(m.deltaSum / time.Duration(m.pairs))
	}
	if !m.lastRecovery.IsZero() {
		r.LastRecovery = m.lastRecovery.UTC().Format(time.RFC3339Nano)
	}
	return r
}

// Use a fixed set of categories. Raw errors can include request URLs,
// proxy credentials or server-controlled text, and have unbounded cardinality.
func errorKind(err error) string {
	var dns *net.DNSError
	var netErr net.Error
	var cert *tls.CertificateVerificationError
	var op *net.OpError
	switch {
	case err == nil:
		return "disconnected"
	case errors.As(err, &dns):
		if dns.Timeout() {
			return "dns_timeout"
		}
		return "dns"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return "timeout"
	case errors.As(err, &cert):
		return "certificate"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "refused"
	case errors.Is(err, syscall.ECONNRESET):
		return "reset"
	case errors.Is(err, syscall.ENETUNREACH), errors.Is(err, syscall.EHOSTUNREACH):
		return "unreachable"
	case strings.HasPrefix(err.Error(), "proxy CONNECT"), strings.HasPrefix(err.Error(), "write CONNECT"), strings.HasPrefix(err.Error(), "read CONNECT"):
		return "proxy"
	case errors.As(err, &op):
		if op.Op == "socks connect" || op.Op == "proxyconnect" {
			return "proxy"
		}
		return "network"
	default:
		return "other"
	}
}
