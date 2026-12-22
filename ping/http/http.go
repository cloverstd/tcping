package http

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/cloverstd/tcping/ping"
	"golang.org/x/net/http/httpguts"
)

var _ ping.Ping = (*Ping)(nil)

func New(method, target string, op *ping.Option, trace bool) (*Ping, error) {
	req, err := http.NewRequest(method, target, nil)
	if err != nil {
		return nil, fmt.Errorf("url or method is invalid, %w", err)
	}
	// Normalize the origin once before choosing a proxy or overriding the
	// destination IP. QUIC must use the same name for DNS, Host and TLS.
	if op.HTTPVersion == "3" {
		host, err := quicHost(req.URL.Hostname())
		if err != nil {
			return nil, fmt.Errorf("invalid HTTP/3 hostname: %w", err)
		}
		if host != req.URL.Hostname() {
			if port := req.URL.Port(); port != "" {
				host = net.JoinHostPort(host, port)
			}
			req.URL.Host = host
		}
	}
	ws := req.URL.Scheme == "ws" || req.URL.Scheme == "wss"
	if ws {
		if req.Method != http.MethodGet || op.HTTPVersion != "" {
			return nil, fmt.Errorf("WebSocket probes require HTTP/1.1 GET")
		}
		if req.URL.Scheme == "wss" {
			req.URL.Scheme = "https"
		} else {
			req.URL.Scheme = "http"
		}
	}
	if err := validateHeaders(op.Headers, ws); err != nil {
		return nil, err
	}

	proxy := op.Proxy
	if !op.Direct && proxy == nil {
		proxy, err = http.ProxyFromEnvironment(req)
		if err != nil {
			return nil, err
		}
	}
	if proxy != nil && (op.HTTPVersion == "3" || op.TargetIP != "") {
		return nil, fmt.Errorf("HTTP/3 and target IP overrides require a direct connection")
	}

	tr := &http.Transport{
		Proxy:             http.ProxyURL(proxy),
		DialContext:       op.DialContext,
		DisableKeepAlives: true,
	}
	if op.HTTPVersion != "" && req.URL.Scheme != "https" {
		return nil, fmt.Errorf("HTTP/%s requires an HTTPS URL", op.HTTPVersion)
	}
	switch op.HTTPVersion {
	case "", "3":
	case "2":
		tr.Protocols = new(http.Protocols)
		tr.Protocols.SetHTTP2(true)
		// HTTPS proxies use the same TLS config for the HTTP/1.1 CONNECT
		// exchange. Validate the final protocol on the response as well.
		if proxy == nil || proxy.Scheme != "https" {
			tr.TLSClientConfig = &tls.Config{VerifyConnection: func(cs tls.ConnectionState) error {
				if cs.NegotiatedProtocol != "h2" {
					return fmt.Errorf("server did not negotiate HTTP/2")
				}
				return nil
			}}
		}
	default:
		return nil, fmt.Errorf("unsupported HTTP version %q", op.HTTPVersion)
	}

	return &Ping{
		url: req.URL.String(), method: req.Method, trace: trace, option: op,
		websocket: ws, proxy: proxy,
		client: &http.Client{
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse
			},
			Transport: tr,
		},
	}, nil
}

func validateHeaders(headers http.Header, ws bool) error {
	for name, values := range headers {
		if !httpguts.ValidHeaderFieldName(name) {
			return fmt.Errorf("invalid HTTP header name")
		}
		for _, v := range values {
			if !httpguts.ValidHeaderFieldValue(v) {
				return fmt.Errorf("invalid HTTP header value for %s", name)
			}
		}
		switch http.CanonicalHeaderKey(name) {
		case "Host":
			if len(values) != 1 || values[0] == "" || !httpguts.ValidHostHeader(values[0]) {
				return fmt.Errorf("expected one valid Host header")
			}
		case "Content-Length", "Transfer-Encoding", "Proxy-Authorization":
			return fmt.Errorf("%s is managed by the HTTP transport", name)
		case "Connection", "Upgrade", "Sec-Websocket-Key", "Sec-Websocket-Version", "Sec-Websocket-Extensions":
			if ws {
				return fmt.Errorf("%s is managed by the WebSocket handshake", name)
			}
		}
	}
	return nil
}

type Ping struct {
	client    *http.Client
	trace     bool
	websocket bool
	proxy     *url.URL
	option    *ping.Option
	method    string
	url       string
}

func (p *Ping) Ping(ctx context.Context) *ping.Stats {
	timeout := p.option.Timeout
	if timeout <= 0 {
		timeout = ping.DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	stats := ping.Stats{Meta: map[string]fmt.Stringer{}, Proxied: p.proxy != nil}
	trace := Trace{quic: p.option.HTTPVersion == "3"}
	var bodyDuration time.Duration
	start := time.Now()
	defer func() {
		stats.Duration = time.Since(start)
		trace.finish(&stats, bodyDuration, p.trace)
	}()
	req, err := http.NewRequestWithContext(trace.WithTrace(ctx), p.method, p.url, nil)
	if err != nil {
		stats.Error = err
		return &stats
	}
	if p.proxy != nil {
		trace.proxyTLS = p.proxy.Scheme == "https"
		trace.tunnel = req.URL.Scheme == "https" || p.proxy.Scheme == "socks5" || p.proxy.Scheme == "socks5h"
	}
	for name, values := range p.option.Headers {
		for _, v := range values {
			req.Header.Add(name, v)
		}
	}
	if host := req.Header.Get("Host"); host != "" {
		req.Host = host
		req.Header.Del("Host")
	}
	if _, ok := req.Header["User-Agent"]; !ok {
		req.Header.Set("User-Agent", p.option.UA)
	}

	if p.websocket {
		prepareWebSocket(req)
	}
	client := p.client
	if trace.quic {
		var closeTransport func()
		client, closeTransport, err = p.quicClient(req, &trace)
		if err != nil {
			stats.Error = err
			return &stats
		}
		defer closeTransport()
	}
	resp, err := client.Do(req)
	if err != nil {
		// Cancel abandoned TLS and proxy handshakes between probes.
		client.CloseIdleConnections()
		stats.Error = err
		return &stats
	}
	defer resp.Body.Close()
	stats.Meta["status"] = Int(resp.StatusCode)
	if req.URL.Scheme == "https" && resp.TLS != nil && len(resp.TLS.PeerCertificates) != 0 {
		stats.CertExpiry = resp.TLS.PeerCertificates[0].NotAfter
	}
	if p.websocket {
		stats.Meta["protocol"] = protocol(resp.Proto)
		stats.Error = checkWebSocket(req, resp)
		stats.Connected = stats.Error == nil
		return &stats
	}
	if p.option.HTTPVersion != "" {
		stats.Meta["protocol"] = protocol(resp.Proto)
		if strconv.Itoa(resp.ProtoMajor) != p.option.HTTPVersion {
			stats.Error = fmt.Errorf("expected HTTP/%s, got %s", p.option.HTTPVersion, resp.Proto)
			return &stats
		}
	}

	bodyStart := time.Now()
	n, err := io.Copy(io.Discard, resp.Body)
	bodyDuration = time.Since(bodyStart)
	trace.observed.body = true
	if n > 0 {
		stats.Meta["bytes"] = Int(n)
	}
	stats.Connected = err == nil
	if err != nil {
		stats.Error = fmt.Errorf("read body failed, %w", err)
	}
	return &stats
}

type Int int

func (i Int) String() string {
	return strconv.Itoa(int(i))
}

type protocol string

func (s protocol) String() string { return string(s) }
