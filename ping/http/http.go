package http

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/cloverstd/tcping/ping"
)

var _ ping.Ping = (*Ping)(nil)

func New(method string, url string, op *ping.Option, trace bool) (*Ping, error) {

	_, err := http.NewRequest(method, url, nil)
	if err != nil {
		return nil, fmt.Errorf("url or method is invalid, %w", err)
	}

	if method == "" {
		method = http.MethodGet
	}
	proxy := http.ProxyFromEnvironment
	if op.Proxy != nil {
		proxy = http.ProxyURL(op.Proxy)
	}

	return &Ping{
		url:    url,
		method: method,
		trace:  trace,
		option: op,
		client: &http.Client{
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				// disable redirect
				return http.ErrUseLastResponse
			},
			Transport: &http.Transport{
				Proxy:             proxy,
				DialContext:       op.DialContext,
				DisableKeepAlives: true,
				ForceAttemptHTTP2: false,
			},
		},
	}, nil
}

type Ping struct {
	client *http.Client
	trace  bool

	option *ping.Option
	method string

	url string
}

func (p *Ping) Ping(ctx context.Context) *ping.Stats {
	timeout := ping.DefaultTimeout
	if p.option.Timeout > 0 {
		timeout = p.option.Timeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	stats := ping.Stats{
		Meta: map[string]fmt.Stringer{},
	}
	var trace Trace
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
	req.Header.Set("user-agent", p.option.UA)
	resp, err := p.client.Do(req)
	if err != nil {
		// Transport can keep a dial alive after request cancellation.
		// Cancel abandoned TLS and proxy handshakes between probes.
		p.client.CloseIdleConnections()
		stats.Error = err
		return &stats
	}
	defer resp.Body.Close()
	stats.Meta["status"] = Int(resp.StatusCode)
	bodyStart := time.Now()
	n, err := io.Copy(io.Discard, resp.Body)
	bodyDuration = time.Since(bodyStart)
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
