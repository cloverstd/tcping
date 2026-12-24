package tcp

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http/httptrace"
	"strconv"
	"time"

	"github.com/cloverstd/tcping/ping"
)

var _ ping.Ping = (*Ping)(nil)

func New(host string, port int, op *ping.Option, tls bool) *Ping {
	return &Ping{
		tls:     tls,
		host:    host,
		address: net.JoinHostPort(host, strconv.Itoa(port)),
		option:  op,
	}
}

type Ping struct {
	option  *ping.Option
	host    string
	address string
	tls     bool
}

func (p *Ping) Ping(ctx context.Context) *ping.Stats {
	timeout := p.option.Timeout
	if timeout <= 0 {
		timeout = ping.DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	stats := ping.Stats{
		Proxied: p.option.Proxy != nil,
		Phases:  make(map[string]time.Duration),
	}
	// Show the phases we actually measured, even without a TLS handshake.
	defer func() {
		stats.Meta = make(map[string]fmt.Stringer, len(stats.Phases))
		for phase, duration := range stats.Phases {
			stats.Meta[phase] = duration
		}
	}()
	var dnsStart time.Time
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		DNSStart: func(httptrace.DNSStartInfo) {
			dnsStart = time.Now()
		},
		DNSDone: func(httptrace.DNSDoneInfo) {
			stats.DNSDuration = time.Since(dnsStart)
		},
	})

	start := time.Now()
	conn, err := p.dial(ctx, &stats)
	stats.Duration = time.Since(start)
	if err != nil {
		stats.Error = err
		if ctx.Err() != nil {
			stats.Error = ctx.Err()
		}
		if oe, ok := err.(*net.OpError); ok && oe.Addr != nil && stats.Address == "" {
			stats.Address = oe.Addr.String()
		}
		return &stats
	}
	defer conn.Close()
	stats.Connected = true
	if !p.tls {
		return &stats
	}

	// Inspect the certificate on the same connection. This is diagnostic
	// metadata only, including for expired and self-signed certificates.
	client := tls.Client(conn, &tls.Config{ServerName: p.host, InsecureSkipVerify: true})
	tlsStart := time.Now()
	err = client.HandshakeContext(ctx)
	stats.Phases["tls"] = time.Since(tlsStart)
	stats.Duration = time.Since(start)
	if err != nil {
		if ctx.Err() != nil {
			stats.Connected = false
			stats.Error = ctx.Err()
		} else {
			stats.Extra = bytes.NewBufferString(fmt.Sprintf("TLS handshake failed, %s", err))
		}
		return &stats
	}
	state := client.ConnectionState()
	if len(state.PeerCertificates) > 0 {
		cert := state.PeerCertificates[0]
		stats.CertExpiry = cert.NotAfter
		stats.Extra = Meta{
			dnsNames:   cert.DNSNames,
			serverName: state.ServerName,
			version:    int(state.Version - tls.VersionTLS10),
			notBefore:  cert.NotBefore,
			notAfter:   cert.NotAfter,
		}
	}
	return &stats
}
