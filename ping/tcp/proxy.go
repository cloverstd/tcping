package tcp

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync"

	"golang.org/x/net/proxy"
)

func (p *Ping) dial(ctx context.Context) (net.Conn, error) {
	op := p.option
	u := op.Proxy
	if u == nil {
		return op.DialContext(ctx, "tcp", p.address)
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
		d, err := proxy.SOCKS5(network, proxyAddress(u, "1080"), auth, &net.Dialer{Resolver: op.Resolver})
		if err != nil {
			return nil, err
		}
		dialer, ok := d.(proxy.ContextDialer)
		if !ok {
			return nil, fmt.Errorf("SOCKS5 dialer does not support cancellation")
		}
		return dialer.DialContext(ctx, "tcp", p.address)
	case "http", "https":
		return p.dialHTTPProxy(ctx, u)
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

func (p *Ping) dialHTTPProxy(ctx context.Context, u *url.URL) (net.Conn, error) {
	port := "80"
	if u.Scheme == "https" {
		port = "443"
	}
	raw, err := p.option.DialContext(ctx, "tcp", proxyAddress(u, port))
	if err != nil {
		return nil, err
	}
	// CONNECT reads and writes must also stop on timeout or Ctrl+C.
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	conn := raw
	if u.Scheme == "https" {
		conn = tls.Client(raw, &tls.Config{ServerName: u.Hostname()})
	}
	conn, err = connect(conn, p.address, u.User)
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
