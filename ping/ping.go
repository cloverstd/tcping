package ping

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

var pinger = map[Protocol]Factory{}

type Factory func(url *url.URL, op *Option) (Ping, error)

func Register(protocol Protocol, factory Factory) {
	pinger[protocol] = factory
}

func Load(protocol Protocol) Factory {
	return pinger[protocol]
}

// Protocol ...
type Protocol int

func (protocol Protocol) String() string {
	switch protocol {
	case TCP:
		return "tcp"
	case HTTP:
		return "http"
	case HTTPS:
		return "https"
	case WS:
		return "ws"
	case WSS:
		return "wss"
	}
	return "unknown"
}

const (
	// TCP is tcp protocol
	TCP Protocol = iota
	// HTTP is http protocol
	HTTP
	// HTTPS is https protocol
	HTTPS
	WS
	WSS
)

// NewProtocol convert protocol string to Protocol
func NewProtocol(protocol string) (Protocol, error) {
	switch strings.ToLower(protocol) {
	case TCP.String():
		return TCP, nil
	case HTTP.String():
		return HTTP, nil
	case HTTPS.String():
		return HTTPS, nil
	case WS.String():
		return WS, nil
	case WSS.String():
		return WSS, nil
	}
	return 0, fmt.Errorf("unsupported protocol %q (expected tcp, http, https, ws or wss)", protocol)
}

type Option struct {
	Headers     http.Header
	HTTPVersion string
	Direct      bool // explicitly bypass environment proxies
	Interface   *net.Interface
	SourceIP    net.IP
	SourceZone  string
	TargetIP    string // socket destination only, keep Host and TLS SNI
	Timeout     time.Duration
	Resolver    *net.Resolver
	Proxy       *url.URL
	UA          string
	Network     string // tcp4 or tcp6 to restrict the address family
}

// SocketControl restricts both TCP and QUIC sockets to the selected device
// where supported. Never retry a failed bind on an unrelated route.
func (op *Option) SocketControl(network, address string, conn syscall.RawConn) error {
	if op.Interface == nil {
		return nil
	}
	var bindErr error
	if err := conn.Control(func(fd uintptr) { bindErr = bindDevice(fd, network, op.Interface) }); err != nil {
		return err
	}
	if bindErr != nil {
		return fmt.Errorf("bind to interface %s: %w", op.Interface.Name, bindErr)
	}
	return nil
}

// DialContext applies the same resolver and IP family to TCP and HTTP probes.
func (op *Option) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if op.Network != "" {
		network = op.Network
	}
	d := net.Dialer{Resolver: op.Resolver, Timeout: op.Timeout}
	if op.Interface != nil {
		d.Control = op.SocketControl
	}
	if op.SourceIP != nil {
		d.LocalAddr = &net.TCPAddr{IP: op.SourceIP, Zone: op.SourceZone}
	}
	if op.TargetIP != "" {
		if op.Proxy != nil {
			return nil, fmt.Errorf("target IP requires a direct connection")
		}
		_, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		addr = net.JoinHostPort(op.TargetIP, port)
	}
	return d.DialContext(ctx, network, addr)
}

// Target is a ping
type Target struct {
	Protocol Protocol
	Host     string
	IP       string
	Port     int
	Proxy    string

	Counter  int
	Interval time.Duration
	Timeout  time.Duration
}

func (target Target) String() string {
	return fmt.Sprintf("%s://%s", target.Protocol, net.JoinHostPort(target.Host, strconv.Itoa(target.Port)))
}

type Stats struct {
	Proxied     bool
	Phases      map[string]time.Duration
	CertExpiry  time.Time
	Connected   bool                    `json:"connected"`
	Error       error                   `json:"error"`
	Duration    time.Duration           `json:"duration"`
	DNSDuration time.Duration           `json:"DNSDuration"`
	Address     string                  `json:"address"`
	Meta        map[string]fmt.Stringer `json:"meta"`
	Extra       fmt.Stringer            `json:"extra"`
}

func (s *Stats) FormatMeta() string {
	keys := make([]string, 0, len(s.Meta))
	for key := range s.Meta {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var builder strings.Builder
	for i, key := range keys {
		builder.WriteString(key)
		builder.WriteString("=")
		builder.WriteString(s.Meta[key].String())
		if i < len(keys)-1 {
			builder.WriteString(" ")
		}
	}
	return builder.String()
}

type Ping interface {
	Ping(ctx context.Context) *Stats
}

func NewPinger(out io.Writer, url *url.URL, ping Ping, interval time.Duration, counter int) *Pinger {
	ctx, cancel := context.WithCancel(context.Background())
	return &Pinger{
		ctx:      ctx,
		cancel:   cancel,
		done:     make(chan struct{}),
		counter:  counter,
		interval: interval,
		out:      out,
		url:      url,
		ping:     ping,
	}
}

type Pinger struct {
	ping Ping

	ctx     context.Context
	cancel  context.CancelFunc
	done    chan struct{}
	runOnce sync.Once

	Quiet     bool
	Color     bool
	Format    string // text, jsonl (probe events and summary) or json (summary)
	Label     string // comparison group
	Detailed  bool
	Timestamp bool

	out io.Writer

	url *url.URL

	interval time.Duration
	counter  int

	counts   measurements
	writeErr error
}

func (p *Pinger) Stop() {
	p.cancel()
}

// Done closes after the loop has finished updating the statistics.
func (p *Pinger) Done() <-chan struct{} {
	return p.done
}

// Ping runs the probe loop once. Repeated calls wait for that run to finish.
func (p *Pinger) Ping() {
	p.runOnce.Do(p.run)
}

func (p *Pinger) run() {
	defer close(p.done)
	defer p.Stop()

	interval := DefaultInterval
	if p.interval > 0 {
		interval = p.interval
	}
	timer := time.NewTimer(0)
	defer timer.Stop()

	for {
		select {
		case <-timer.C:
			if p.ctx.Err() != nil {
				return
			}
			stats := p.ping.Ping(p.ctx)
			if errors.Is(stats.Error, context.Canceled) {
				return
			}
			p.logStats(stats)
			if p.writeErr != nil || (p.counter > 0 && p.counts.sent >= p.counter) {
				return
			}
			timer.Reset(interval)
		case <-p.ctx.Done():
			return
		}
	}
}

// Result ...
type Result struct {
	Counter        int
	SuccessCounter int
	Target         *Target

	MinDuration   time.Duration
	MaxDuration   time.Duration
	TotalDuration time.Duration
}

// Avg return the average time of ping
func (result Result) Avg() time.Duration {
	if result.SuccessCounter == 0 {
		return 0
	}
	return result.TotalDuration / time.Duration(result.SuccessCounter)
}

// Failed return failed counter
func (result Result) Failed() int {
	return result.Counter - result.SuccessCounter
}

func (result Result) String() string {
	const resultTpl = `
Ping statistics {{.Target}}
	{{.Counter}} probes sent.
	{{.SuccessCounter}} successful, {{.Failed}} failed.
Approximate trip times:
	Minimum = {{.MinDuration}}, Maximum = {{.MaxDuration}}, Average = {{.Avg}}`
	t := template.Must(template.New("result").Parse(resultTpl))
	res := bytes.NewBufferString("")
	_ = t.Execute(res, result)
	return res.String()
}
