package tcp

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/cloverstd/tcping/ping"
	"golang.org/x/net/proxy"
)

// dialer records the actual TCP peer and separates the first hop from
// tunnel negotiation. Each probe owns its dialer, including SOCKS5's
// forwarding Dialer, so all paths apply the same source and DNS options.
type dialer struct {
	option      *ping.Option
	stats       *ping.Stats
	connectedAt time.Time
}

func (d *dialer) Dial(network, address string) (net.Conn, error) {
	return d.DialContext(context.Background(), network, address)
}

func (d *dialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	start := time.Now()
	conn, err := d.option.DialContext(ctx, network, address)
	end := time.Now()
	var dnsErr *net.DNSError
	if !errors.As(err, &dnsErr) {
		phase := "connect"
		if d.stats.Proxied {
			phase = "proxy_connect"
		}
		d.stats.Phases[phase] = end.Sub(start) - d.stats.DNSDuration
	}
	if err == nil {
		d.connectedAt = end
		d.stats.Address = conn.RemoteAddr().String()
	}
	return conn, err
}

func (p *Ping) dial(ctx context.Context, stats *ping.Stats) (net.Conn, error) {
	op := p.option
	d := &dialer{option: op, stats: stats}
	u := op.Proxy
	if u == nil {
		return d.DialContext(ctx, "tcp", p.address)
	}
	switch u.Scheme {
	case "socks5":
		network := op.Network
		if network == "" {
			network = "tcp"
		}
		var auth *proxy.Auth
		if u.User != nil {
			password, _ := u.User.Password()
			auth = &proxy.Auth{User: u.User.Username(), Password: password}
		}
		socks, err := proxy.SOCKS5(network, proxyAddress(u, "1080"), auth, d)
		if err != nil {
			return nil, err
		}
		tunnel, ok := socks.(proxy.ContextDialer)
		if !ok {
			return nil, fmt.Errorf("SOCKS5 dialer does not support cancellation")
		}
		conn, err := tunnel.DialContext(ctx, "tcp", p.address)
		if !d.connectedAt.IsZero() {
			stats.Phases["tunnel"] = time.Since(d.connectedAt)
		}
		return conn, err
	case "http", "https":
		return p.dialHTTPProxy(ctx, u, d)
	default:
		return nil, fmt.Errorf("unsupported proxy scheme %q", u.Scheme)
	}
}

func proxyAddress(u *url.URL, defaultPort string) string {
	if u.Port() != "" {
		return u.Host
	}
	return net.JoinHostPort(u.Hostname(), defaultPort)
}

func (p *Ping) dialHTTPProxy(ctx context.Context, u *url.URL, d *dialer) (net.Conn, error) {
	port := "80"
	if u.Scheme == "https" {
		port = "443"
	}
	raw, err := d.DialContext(ctx, "tcp", proxyAddress(u, port))
	if err != nil {
		return nil, err
	}
	conn := raw
	if u.Scheme == "https" {
		client := tls.Client(raw, &tls.Config{ServerName: u.Hostname()})
		start := time.Now()
		err := client.HandshakeContext(ctx)
		d.stats.Phases["proxy_tls"] = time.Since(start)
		if err != nil {
			raw.Close()
			return nil, fmt.Errorf("proxy TLS: %w", err)
		}
		conn = client
	}
	// CONNECT reads and writes must also stop on timeout or Ctrl+C.
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	start := time.Now()
	conn, err = connect(conn, p.address, u.User)
	d.stats.Phases["tunnel"] = time.Since(start)
	if !stop() {
		return nil, ctx.Err()
	}
	if err != nil {
		raw.Close()
		return nil, err
	}
	return conn, nil
}

func connect(conn net.Conn, target string, user *url.Userinfo) (net.Conn, error) {
	req := &http.Request{
		Method: http.MethodConnect,
		URL:    &url.URL{Host: target},
		Header: make(http.Header),
	}
	if user != nil {
		password, _ := user.Password()
		credentials := base64.StdEncoding.EncodeToString([]byte(user.Username() + ":" + password))
		req.Header.Set("Proxy-Authorization", "Basic "+credentials)
	}
	if err := req.Write(conn); err != nil {
		return nil, fmt.Errorf("write CONNECT: %w", err)
	}
	// A successful CONNECT switches protocols at the end of the headers.
	// Never drain a response body on the tunnel.
	reader := bufio.NewReader(io.LimitReader(conn, 64<<10))
	resp, err := http.ReadResponse(reader, req)
	if err != nil {
		return nil, fmt.Errorf("read CONNECT response: %w", err)
	}
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("proxy CONNECT failed: %d", resp.StatusCode)
	}
	if reader.Buffered() > 0 {
		// The target may have sent a banner in the same packet. Drain just
		// the buffered bytes before reading directly from the unbounded tunnel.
		return &tunnelConn{Conn: conn, reader: reader}, nil
	}
	return conn, nil
}

type tunnelConn struct {
	net.Conn
	readMu sync.Mutex
	reader *bufio.Reader
}

func (c *tunnelConn) Read(b []byte) (int, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()
	if c.reader.Buffered() > 0 {
		return c.reader.Read(b)
	}
	return c.Conn.Read(b)
}
