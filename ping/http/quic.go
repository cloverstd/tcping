package http

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"
	"golang.org/x/net/idna"
)

func quicHost(host string) (string, error) {
	if _, err := netip.ParseAddr(host); err == nil {
		return host, nil
	}
	return idna.Lookup.ToASCII(host)
}

// Each probe owns its transport and UDP socket. Use the request context for
// the handshake: the HTTP/3 connection pool normally detaches dials from it.
func (p *Ping) quicClient(req *http.Request, trace *Trace) (*http.Client, func(), error) {
	op := p.option
	host := req.URL.Hostname()
	if op.TargetIP != "" {
		host = op.TargetIP
	}
	host, err := quicHost(host)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid HTTP/3 hostname: %w", err)
	}
	port := 443
	if req.URL.Port() != "" {
		n, err := strconv.ParseUint(req.URL.Port(), 10, 16)
		if err != nil || n == 0 {
			return nil, nil, fmt.Errorf("invalid UDP port")
		}
		port = int(n)
	}
	family := strings.TrimPrefix(op.Network, "tcp")
	if family == "" && op.SourceIP != nil {
		family = "6"
		if op.SourceIP.To4() != nil {
			family = "4"
		}
	}
	resolver := op.Resolver
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	ips, err := resolver.LookupNetIP(req.Context(), "ip"+family, host)
	if err != nil {
		return nil, nil, err
	}
	if len(ips) == 0 {
		return nil, nil, fmt.Errorf("no address for %s", host)
	}
	ip := ips[0].Unmap()
	network := "udp6"
	if ip.Is4() {
		network = "udp4"
	}
	remote := &net.UDPAddr{IP: ip.AsSlice(), Port: port, Zone: ip.Zone()}
	local := &net.UDPAddr{IP: op.SourceIP, Zone: op.SourceZone}
	var lc net.ListenConfig
	if op.Interface != nil {
		lc.Control = op.SocketControl
	}
	socket, err := lc.ListenPacket(req.Context(), network, local.String())
	if err != nil {
		return nil, nil, err
	}
	transport := &http3.Transport{
		TLSClientConfig: p.client.Transport.(*http.Transport).TLSClientConfig,
		Dial: func(_ context.Context, _ string, tlsCfg *tls.Config, cfg *quic.Config) (*quic.Conn, error) {
			start := time.Now()
			conn, err := quic.Dial(req.Context(), socket, remote, tlsCfg, cfg)
			trace.mu.Lock()
			trace.address = ip.String()
			trace.observed.quic = true
			trace.QUICDuration = time.Since(start)
			trace.mu.Unlock()
			return conn, err
		},
	}
	client := &http.Client{Transport: transport, CheckRedirect: p.client.CheckRedirect}
	return client, func() {
		transport.Close()
		socket.Close()
	}, nil
}
