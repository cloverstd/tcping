package ping

import (
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// FormatIP trims spaces and brackets IPv6 addresses for use in a URL.
func FormatIP(IP string) (string, error) {

	host := strings.Trim(IP, "[ ]")
	if parseIP := net.ParseIP(host); parseIP != nil {
		// valid ip
		if parseIP.To4() == nil {
			// ipv6
			host = fmt.Sprintf("[%s]", host)
		}
		return host, nil
	}
	return "", fmt.Errorf("error IP format")
}

// ParseDuration treats a bare integer as milliseconds.
func ParseDuration(t string) (time.Duration, error) {
	if _, err := strconv.ParseInt(t, 10, 64); err == nil {
		t += "ms"
	}
	return time.ParseDuration(t)
}

// ParseAddress defaults to TCP. A bare IPv6 literal always denotes the entire host.
func ParseAddress(addr string) (*url.URL, error) {
	if ip, err := netip.ParseAddr(addr); err == nil && ip.Is6() {
		return &url.URL{Scheme: "tcp", Host: "[" + addr + "]"}, nil
	}
	if !strings.Contains(addr, "://") {
		addr = "tcp://" + addr
	}
	u, err := url.Parse(addr)
	if err != nil {
		return nil, err
	}
	if u.Hostname() == "" || strings.HasSuffix(u.Host, ":") {
		return nil, fmt.Errorf("missing host or port")
	}
	if strings.Count(u.Host, ":") > 1 && !strings.HasPrefix(u.Host, "[") {
		return nil, fmt.Errorf("enclose IPv6 addresses in brackets in URLs")
	}
	return u, nil
}
