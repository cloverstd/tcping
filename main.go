package main

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/cloverstd/tcping/ping"
	"github.com/cloverstd/tcping/ping/http"
	"github.com/cloverstd/tcping/ping/tcp"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

var (
	version   = "dev"
	gitCommit = "unknown"
)

type options struct {
	version, quiet, continuous, meta bool
	check                            bool
	ipv4, ipv6                       bool
	counter                          int
	timeout, interval                string
	method, userAgent, proxy         string
	dnsServers                       []string
}

func newCommand() *cobra.Command {
	var o options
	cmd := &cobra.Command{
		Use:          "tcping [flags] host|URL [port]",
		Short:        "Measure TCP connection time or HTTP response time",
		SilenceUsage: true,
		Example: `  tcping example.com 443
  tcping -6 -c 2 '[::1]:8080'
  tcping --check example.com 443 -x socks5://127.0.0.1:1080
  tcping --meta https://example.com/
  tcping -q -c 10 -I 250ms localhost 8080`,
		RunE: o.run,
	}
	f := cmd.Flags()
	f.BoolVarP(&o.version, "version", "v", false, "Show version and commit")
	f.IntVarP(&o.counter, "counter", "c", ping.DefaultCounter, "Number of probes (0 runs until interrupted)")
	f.BoolVarP(&o.continuous, "continuous", "t", false, "Run until interrupted (same as -c 0)")
	f.BoolVarP(&o.quiet, "quiet", "q", false, "Print only the summary")
	f.BoolVar(&o.check, "check", false, "Probe once and return success for a TCP connection or HTTP 200")
	cmd.MarkFlagsMutuallyExclusive("check", "counter")
	cmd.MarkFlagsMutuallyExclusive("check", "continuous")
	f.BoolVarP(&o.ipv4, "ipv4", "4", false, "Dial using IPv4 only")
	f.BoolVarP(&o.ipv6, "ipv6", "6", false, "Dial using IPv6 only")
	f.StringVarP(&o.timeout, "timeout", "T", "1s", "Timeout per probe (e.g. 500ms, 2s, or milliseconds)")
	f.StringVarP(&o.interval, "interval", "I", ping.DefaultInterval.String(), "Delay between probes (e.g. 500ms, 2s, or milliseconds)")
	f.StringArrayVarP(&o.dnsServers, "dns-server", "D", nil, "DNS server address (default port 53, repeatable)")
	f.BoolVar(&o.meta, "meta", false, "Inspect TCP peer TLS certificates or show HTTP phase timings")
	f.StringVar(&o.method, "http-method", "GET", "HTTP request method")
	f.StringVar(&o.userAgent, "user-agent", "tcping", "HTTP User-Agent header")
	f.StringVarP(&o.proxy, "proxy", "x", "", "Proxy URL for TCP and HTTP(S) probes (http, https, socks5)")
	return cmd
}

func (o *options) run(cmd *cobra.Command, args []string) error {
	out := cmd.OutOrStdout()
	if o.version {
		fmt.Fprintf(out, "version: %s\ngit: %s\n", version, gitCommit)
		return nil
	}
	if len(args) == 0 {
		if o.check {
			return fmt.Errorf("--check requires a target")
		}
		return cmd.Help()
	}
	if len(args) > 2 {
		return fmt.Errorf("expected a host or URL and an optional port")
	}
	if o.ipv4 && o.ipv6 {
		return fmt.Errorf("-4 and -6 are mutually exclusive")
	}
	if o.counter < 0 || (o.continuous && cmd.Flags().Changed("counter") && o.counter != 0) {
		return fmt.Errorf("use -c with a non-negative count or -t to run continuously")
	}
	if o.continuous {
		o.counter = 0
	}

	target, err := parseTarget(args)
	if err != nil {
		return err
	}
	timeout, err := positiveDuration("timeout", o.timeout)
	if err != nil {
		return err
	}
	interval, err := positiveDuration("interval", o.interval)
	if err != nil {
		return err
	}
	probe, err := o.newProbe(target, timeout)
	if err != nil {
		return err
	}
	if o.check {
		stats := probe.Ping(cmd.Context())
		if stats.Error != nil {
			return stats.Error
		}
		if status := stats.Meta["status"]; status != nil && status != http.Int(200) {
			return fmt.Errorf("HTTP status %s (expected 200)", status)
		}
		return nil
	}

	pinger := ping.NewPinger(out, target, probe, interval, o.counter)
	pinger.Quiet = o.quiet
	if f, ok := out.(*os.File); ok {
		pinger.Color = os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb" && term.IsTerminal(int(f.Fd()))
	}
	go pinger.Ping()
	select {
	case <-cmd.Context().Done():
		pinger.Stop()
		<-pinger.Done()
	case <-pinger.Done():
	}
	pinger.Summarize()
	return nil
}

func parseTarget(args []string) (*url.URL, error) {
	u, err := ping.ParseAddress(args[0])
	if err != nil {
		return nil, fmt.Errorf("invalid target: %w", err)
	}
	if _, err := ping.NewProtocol(u.Scheme); err != nil {
		return nil, err
	}
	port := u.Port()
	if len(args) == 2 {
		port = args[1]
	} else if port == "" {
		port = "80"
		if u.Scheme == "https" {
			port = "443"
		}
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil || n == 0 {
		return nil, fmt.Errorf("invalid port %q (expected 1-65535)", port)
	}
	u.Host = net.JoinHostPort(u.Hostname(), strconv.Itoa(int(n)))
	return u, nil
}

func positiveDuration(name, value string) (time.Duration, error) {
	d, err := ping.ParseDuration(value)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("invalid %s %q (expected a positive duration)", name, value)
	}
	return d, nil
}

func (o *options) newProbe(target *url.URL, timeout time.Duration) (ping.Ping, error) {
	op := &ping.Option{Timeout: timeout, UA: o.userAgent}
	if o.ipv4 {
		op.Network = "tcp4"
	} else if o.ipv6 {
		op.Network = "tcp6"
	}
	if len(o.dnsServers) > 0 {
		resolver, err := newResolver(o.dnsServers)
		if err != nil {
			return nil, err
		}
		op.Resolver = resolver
	}
	if o.proxy != "" {
		proxy, err := ping.ParseAddress(o.proxy)
		if err != nil || (proxy.Scheme != "http" && proxy.Scheme != "https" && proxy.Scheme != "socks5") {
			return nil, fmt.Errorf("invalid proxy URL (expected http, https or socks5)")
		}
		if port := proxy.Port(); port != "" {
			if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
				return nil, fmt.Errorf("invalid proxy port (expected 1-65535)")
			}
		}
		op.Proxy = proxy
	}
	if target.Scheme == "tcp" {
		port, _ := strconv.Atoi(target.Port()) // validated by parseTarget
		return tcp.New(target.Hostname(), port, op, o.meta), nil
	}
	return http.New(o.method, target.String(), op, o.meta)
}

func dnsAddress(server string) (string, error) {
	u, err := ping.ParseAddress(server)
	if err != nil || u.Scheme != "tcp" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("invalid DNS server %q", server)
	}
	port := u.Port()
	if port == "" {
		port = "53"
	}
	if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
		return "", fmt.Errorf("invalid DNS port %q", port)
	}
	return net.JoinHostPort(u.Hostname(), port), nil
}

func newResolver(servers []string) (*net.Resolver, error) {
	addrs := make([]string, 0, len(servers))
	for _, server := range servers {
		addr, err := dnsAddress(server)
		if err != nil {
			return nil, err
		}
		addrs = append(addrs, addr)
	}
	return &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			var d net.Dialer
			var err error
			for _, addr := range addrs {
				var conn net.Conn
				conn, err = d.DialContext(ctx, network, addr)
				if err == nil {
					return conn, nil
				}
			}
			return nil, err
		},
	}, nil
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := newCommand().ExecuteContext(ctx); err != nil {
		os.Exit(1)
	}
}
