package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/cloverstd/tcping/ping"
	"golang.org/x/term"
)

// A comparison varies only one property of a connection. Validate all groups
// before starting any network traffic, especially when a proxy is involved.
type probeGroup struct {
	label string
	probe ping.Ping
}

func (o options) probes(target *url.URL, timeout time.Duration) ([]probeGroup, error) {
	var groups []probeGroup
	add := func(label string, group options) error {
		p, err := group.newProbe(target, timeout)
		if err != nil {
			return err
		}
		groups = append(groups, probeGroup{label, p})
		return nil
	}
	if o.dual || o.compareDNS {
		if _, err := netip.ParseAddr(target.Hostname()); err == nil || o.targetIP != "" {
			return nil, fmt.Errorf("dual-stack and DNS comparisons require a hostname without --target-ip")
		}
	}
	switch {
	case o.dual:
		if o.source != "" {
			return nil, fmt.Errorf("--dual-stack cannot bind one --source-ip, use --interface instead")
		}
		o.ipv4 = true
		if err := add("IPv4", o); err != nil {
			return nil, err
		}
		o.ipv4, o.ipv6 = false, true
		if err := add("IPv6", o); err != nil {
			return nil, err
		}
	case o.compareDNS:
		if len(o.dnsServers) < 2 {
			return nil, fmt.Errorf("--compare-dns requires at least two -D servers")
		}
		seen := map[string]bool{}
		for _, server := range o.dnsServers {
			addr, err := dnsAddress(server)
			if err != nil {
				return nil, err
			}
			if seen[addr] {
				return nil, fmt.Errorf("duplicate DNS server %q", addr)
			}
			seen[addr] = true
			group := o
			group.dnsServers = []string{addr}
			if err := add("DNS "+addr, group); err != nil {
				return nil, err
			}
		}
	case o.compareDirect:
		if o.proxy == "" {
			return nil, fmt.Errorf("--compare-direct requires an explicit -x proxy")
		}
		if err := add("proxy", o); err != nil {
			return nil, err
		}
		o.proxy, o.direct = "", true
		if err := add("direct", o); err != nil {
			return nil, err
		}
	default:
		if err := add("", o); err != nil {
			return nil, err
		}
	}
	return groups, nil
}

// Respect HTTP_PROXY, HTTPS_PROXY and NO_PROXY even when a comparison or IP
// pin cannot be performed through a proxy. Never silently bypass the proxy.
func (o options) requireDirect(target *url.URL) error {
	if o.proxy != "" {
		return fmt.Errorf("this option requires a direct connection, remove -x")
	}
	if o.direct || target.Scheme == "tcp" {
		return nil
	}
	u := *target
	switch u.Scheme {
	case "ws":
		u.Scheme = "http"
	case "wss":
		u.Scheme = "https"
	}
	proxy, err := http.ProxyFromEnvironment(&http.Request{URL: &u})
	if err != nil {
		return err
	}
	if proxy != nil {
		return fmt.Errorf("an environment proxy is active, use --direct to explicitly allow a direct connection")
	}
	return nil
}

func (o options) configureConnection(target *url.URL, op *ping.Option) error {
	if o.dual || o.compareDNS || o.targetIP != "" || o.http3 {
		if err := o.requireDirect(target); err != nil {
			return err
		}
	}
	if o.http2 || o.http3 {
		if target.Scheme != "https" {
			return fmt.Errorf("--http2 and --http3 require an HTTPS target")
		}
		op.HTTPVersion = "2"
		if o.http3 {
			op.HTTPVersion = "3"
		}
	}
	if len(o.headers) > 0 {
		if target.Scheme == "tcp" {
			return fmt.Errorf("--header requires HTTP(S) or WebSocket")
		}
		op.Headers = make(http.Header)
		for _, header := range o.headers {
			key, value, ok := strings.Cut(header, ":")
			if !ok || key == "" || strings.ContainsAny(header, "\r\n") {
				return fmt.Errorf("invalid --header, expected 'Name: value'")
			}
			op.Headers.Add(key, strings.TrimSpace(value))
		}
	}
	var family int
	if o.ipv4 {
		family = 4
	} else if o.ipv6 {
		family = 6
	}
	if o.targetIP != "" {
		ip := net.ParseIP(o.targetIP)
		if ip == nil {
			return fmt.Errorf("invalid --target-ip %q", o.targetIP)
		}
		if len(o.dnsServers) > 0 {
			return fmt.Errorf("--target-ip bypasses DNS, remove -D")
		}
		if family != 0 && family != ipFamily(ip) {
			return fmt.Errorf("--target-ip does not match the requested address family")
		}
		family = ipFamily(ip)
		op.TargetIP = ip.String()
	} else if family == 0 && o.proxy == "" {
		if ip := net.ParseIP(target.Hostname()); ip != nil {
			family = ipFamily(ip)
		}
	}
	if o.source != "" {
		ip, err := netip.ParseAddr(o.source)
		if err != nil || ip.IsUnspecified() || ip.IsMulticast() {
			return fmt.Errorf("invalid --source-ip %q", o.source)
		}
		op.SourceIP, op.SourceZone = ip.Unmap().AsSlice(), ip.Zone()
		if family != 0 && family != ipFamily(op.SourceIP) {
			return fmt.Errorf("--source-ip does not match the requested address family")
		}
	}
	if o.iface != "" {
		dev, err := net.InterfaceByName(o.iface)
		if err != nil {
			return err
		}
		op.Interface = dev
		ip, zone, err := interfaceAddress(dev, family)
		if err != nil {
			return err
		}
		op.SourceIP, op.SourceZone = ip, zone
	}
	if op.SourceIP != nil {
		op.Network = fmt.Sprintf("tcp%d", ipFamily(op.SourceIP))
	}
	return nil
}

func ipFamily(ip net.IP) int {
	if ip.To4() != nil {
		return 4
	}
	return 6
}

// Prefer IPv4 for an unspecified family and avoid link-local addresses
// when a routable address is available on the same device.
func interfaceAddress(dev *net.Interface, family int) (net.IP, string, error) {
	addrs, err := dev.Addrs()
	if err != nil {
		return nil, "", err
	}
	var selected net.IP
	for _, addr := range addrs {
		n, ok := addr.(*net.IPNet)
		if !ok || n.IP.IsUnspecified() || n.IP.IsMulticast() || (family != 0 && ipFamily(n.IP) != family) {
			continue
		}
		if selected == nil || (selected.IsLinkLocalUnicast() && !n.IP.IsLinkLocalUnicast()) {
			selected = n.IP
		}
		if n.IP.To4() != nil && !n.IP.IsLinkLocalUnicast() {
			return n.IP, "", nil
		}
	}
	if selected == nil {
		return nil, "", fmt.Errorf("no matching source address on interface %s", dev.Name)
	}
	if selected.IsLinkLocalUnicast() && selected.To4() == nil {
		return selected, dev.Name, nil
	}
	return selected, "", nil
}

type lockedOutput struct {
	mu  sync.Mutex
	out io.Writer
}

func (w *lockedOutput) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.out.Write(data)
}

func (o options) measure(ctx context.Context, out io.Writer, target *url.URL, groups []probeGroup, interval time.Duration) error {
	writer := &lockedOutput{out: out}
	color := false
	if f, ok := out.(*os.File); ok {
		color = os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb" && term.IsTerminal(int(f.Fd()))
	}
	var pingers []*ping.Pinger
	for _, g := range groups {
		p := ping.NewPinger(writer, target, g.probe, interval, o.counter)
		p.Label, p.Format, p.Quiet, p.Color = g.label, o.format, o.quiet, color
		p.Detailed, p.Timestamp = o.detailed || len(groups) > 1, o.timestamp
		pingers = append(pingers, p)
	}
	stop := context.AfterFunc(ctx, func() {
		for _, p := range pingers {
			p.Stop()
		}
	})
	defer stop()
	for _, p := range pingers {
		go p.Ping()
	}
	for _, p := range pingers {
		<-p.Done()
	}
	return ping.WriteSummaries(out, pingers)
}
