# tcping

[简体中文](README.zh-CN.md) · [Releases](https://github.com/cloverstd/tcping/releases) · [Builds](https://github.com/cloverstd/tcping/actions/workflows/build.yaml)

`tcping` measures TCP connections, HTTP requests and WebSocket handshakes. Each probe opens a fresh connection. It works without ICMP or administrator privileges.

```sh
tcping example.com 443                     # Can I open this port?
tcping --meta https://example.com/         # Where did the request spend its time?
tcping --check http://localhost:9000/health # Did this endpoint return 200?
```

## Install

With Homebrew, check the version and architecture with `brew info cloverstd/tap/tcping-go`, then use `brew install cloverstd/tap/tcping-go`. Homebrew’s default `tcping` formula installs a different project. Check `type -a tcping` and `tcping --version` if there is a conflict. This page describes the source tree. Build from source to use features that are not yet in a release.

Download an archive for your OS and architecture from [Releases](https://github.com/cloverstd/tcping/releases), extract it and put `tcping` (Windows: `tcping.exe`) on your `PATH`.

Starting with v0.2.0, choose `tcping-linux-arm64-<version>.tar.gz` for 64-bit ARM Linux or `tcping-darwin-arm64-<version>.tar.gz` for Apple Silicon Macs. Verify your download against `SHA256SUMS` from the same release.

Building from source requires [Go 1.27.5](https://go.dev/dl/) or newer. CI uses the version in [go.mod](go.mod) for tests and release builds. Run these commands in the repository root.

```sh
go build -o tcping .
./tcping --help
```

Use `go install .` to install into `GOBIN` or, by default, `$(go env GOPATH)/bin`.

## Choose a target

```text
tcping [flags] host|URL [port]
```

| Target | What gets measured | Default port |
| --- | --- | --- |
| `example.com`, `tcp://example.com` | DNS lookup and TCP connection | 80 |
| `http://example.com/health` | HTTP request through the end of the response body | 80 |
| `https://example.com/health` | HTTPS request including certificate verification and body transfer | 443 |
| `ws://example.com/ws` | WebSocket opening handshake | 80 |
| `wss://example.com/ws` | WebSocket opening handshake with TLS certificate verification | 443 |

A separate port argument overrides the port in the target. A bare host on port 443 still uses TCP. Include `https://` to make an HTTPS request.

### IPv4 and IPv6

By default Go chooses a reachable address. Use `-4` or `-6` to restrict the address family, or `--dual-stack` to test both concurrently. For an IPv6 literal, pass the port separately or bracket the address when including the port. Quote brackets in shells that expand them.

```sh
tcping -4 example.com 443
tcping -6 example.com 443
tcping ::1 9000
tcping '[::1]:9000'
tcping 'http://[::1]:9000/health'
```

### Compare connection paths

```sh
tcping --dual-stack -c 20 example.com 443
tcping --compare-dns -D 1.1.1.1 -D 8.8.8.8 -c 10 example.com 443
tcping --compare-direct -x http://127.0.0.1:3128 --meta https://example.com/
```

Choose one comparison per run. Each group runs independently in parallel with its own count, timeout and interval. For example, `--dual-stack -c 20` attempts 20 probes per family. Labels identify each result and the detailed summaries appear in configuration order. Use `-q` to see just the summaries.

- Dual-stack and DNS comparisons need a hostname and a direct connection. DNS comparison runs a full probe through each distinct resolver, so compare **Average DNS** for lookup time and **Average** for end-to-end time. Go's resolver may use a local hosts entry. Choose a hostname that requires a lookup.
- `--compare-direct` explicitly sends requests both through `-x` and directly, including any custom headers. Only enable it when direct access is appropriate. A failed proxy probe never triggers an automatic direct retry.

### Select a local address or destination

```sh
tcping --source-ip 127.0.0.1 localhost 9000
tcping --interface eth0 -4 example.com 443
tcping --target-ip 192.0.2.10 https://api.example.com/health
```

Replace the interface and example addresses with your own. Choose either `--source-ip` or `--interface`. The latter picks a source address from the interface, preferring IPv4 when available. On Linux and macOS, tcping also binds the socket to the device. Restricted environments may deny this operation. On other platforms, routing follows the OS routing table. These settings apply to the service or proxy connection. For a dual-stack comparison, use an interface with both address families.

`--target-ip` connects directly to a chosen address while retaining the original hostname for HTTP Host, TLS SNI and certificate checks. It bypasses destination DNS and cannot be combined with `-D`, a proxy or a dual-stack or DNS comparison.

### Repeated probes

```sh
tcping -q -c 10 -I 250ms -T 2s localhost 9000
tcping -t -I 5s https://example.com/
```

The default is four probes. Each probe has a one-second timeout, followed by a one-second pause before the next one. Press **Ctrl+C** to stop and print the summary. An interrupted probe is excluded from the totals.

### HTTP versions and WebSocket checks

```sh
tcping --http2 --meta -H 'Accept: application/json' -H 'X-Client: monitor' https://example.com/
tcping --http3 --meta -T 3s https://example.com/
tcping --check -H 'Origin: https://example.com' wss://example.com/ws
```

Request HTTP/2 or HTTP/3 explicitly with an HTTPS URL. Probes fail if the required protocol is unavailable. HTTP/3 uses QUIC over UDP, connects directly and reports the handshake as `quic`. It uses the first DNS answer matching the requested address family. Use an endpoint that supports the selected protocol.

For WebSocket targets, tcping performs an HTTP/1.1 GET upgrade, validates the 101 response and handshake headers, then closes the connection without sending application messages. It generates the upgrade and handshake headers. You can supply `Origin` or offer a subprotocol using `-H`. Avoid putting secrets on a command line that other users can read.

### Proxies

```sh
tcping --http-method HEAD --user-agent my-monitor https://example.com/
tcping -x http://127.0.0.1:3128 https://example.com/
tcping -x socks5://127.0.0.1:1080 https://example.com/
tcping example.com 443 -x socks5://127.0.0.1:1080
tcping --check example.com 443 -x http://127.0.0.1:3128
```

TCP probes connect directly by default. With `-x`, the proxy resolves the target hostname. A TCP check succeeds when SOCKS5 or HTTP(S) CONNECT establishes the tunnel. The timing includes proxy negotiation. A refusal fails the probe without retrying directly. HTTPS proxy certificates are verified.

HTTP(S) and WebSocket probes follow Go's `HTTP_PROXY`, `HTTPS_PROXY` and `NO_PROXY` rules unless you supply `-x` or `--direct`. When an environment proxy applies, direct-only features require an explicit `--direct`. With a proxy, the peer address, DNS timing and the `-4`, `-6` and `-D` options refer to the connection to the proxy.

TCP probes show proxy phases by default. For HTTP(S) and WebSocket probes, use `--meta`. `proxy_connect` measures the TCP connection to the proxy, `proxy_tls` its TLS handshake and `tunnel` the SOCKS5 or CONNECT negotiation. The tunnel time can include name resolution and connection work on the proxy. The client cannot time those separately. `tls` refers to the target handshake.

## Read the results

TCP probes show DNS and connection times by default. In this local test, the first lookup took about 76 ms. Both connections took less than 0.2 ms.

```text
Ping tcp://service.test.:34073(127.0.0.1:34073) connected - time=76.114644ms dns=75.949341ms connect=161.368µs
Ping tcp://service.test.:34073(127.0.0.1:34073) connected - time=641.556µs dns=544.415µs connect=94.426µs
```

- `time` is the total probe time. `dns` measures name resolution and is zero for an IP literal. `connect` measures the TCP connection attempt excluding DNS, TLS and tunnel negotiation.
- The TCP summary shows **Average DNS** and **Average TCP connect** alongside the overall average, even with `-q`. Connection averages include failed attempts such as refusals. If DNS fails before dialing, that probe has no connection sample.
- With `-x`, look for `proxy_connect` and **Average proxy connect**. A transparent proxy can complete the TCP handshake locally, so a short `connect` can reflect the local listener. Try `tcping --meta https://example.com/` to see TLS and first-byte timings.

A sample from a local HTTP service with `-c 1 --meta` looks like this.

```text
Ping http://127.0.0.1:40579/health(127.0.0.1) connected - time=789.855µs dns=0s bytes=2 status=200
 connect=81.302µs request=92.86µs wait_response=405.843µs response_body=73.515µs

Ping statistics http://127.0.0.1:40579/health
    1 probes sent.
    1 successful, 0 failed.
Approximate trip times:
    Minimum = 789.855µs, Maximum = 789.855µs, Average = 789.855µs
```

- The summary includes the total durations of completed failures and successes.
- HTTP probes report the first response without following redirects. A complete response counts as connected even for a 404 or 500. `bytes` appears for nonempty response bodies.
- HTTP `--meta` adds TCP connect, TLS (when used), request write, first-byte wait and response body timings.
- TCP `--meta` attempts a TLS handshake on the same connection and includes it in `time`. It can display expired or self-signed certificates. Use HTTPS to check certificate trust.
- Failures are highlighted in a terminal. Set `NO_COLOR=1` to disable color. Redirected output stays plain.

### Statistics and machine-readable results

```sh
tcping --stats --timestamp -c 100 example.com 443
tcping --format json --dual-stack -c 10 example.com 443
tcping --format jsonl -t -I 5s https://example.com/ > probes.jsonl
```

`--stats` adds success percentage, latency percentiles, jitter, failure streaks, error counts and recovery details. The overall averages include completed failures. P50, P95 and P99 use nearest rank over the latest 4,096 successful probes at most. Check the sample count before interpreting high percentiles. Jitter is the mean absolute duration change between adjacent successful probes across the run, skipping gaps caused by failures. Downtime runs from the first observed failure until the next success or the last observed failure if still down.

| Format | Output |
| --- | --- |
| `text` | Human-readable probes and summary. Add `--timestamp` for UTC probe completion times. |
| `json` | A single summary, or an array of summaries for comparisons. |
| `jsonl` | One `probe` object per completed attempt and a final `summary` per group. With `-q`, only summary lines are written. |

JSON uses milliseconds for durations. TCP probes report `dns_ms` and `phases_ms.connect` (or `phases_ms.proxy_connect` with `-x`). Summaries include `avg_connect_ms` or `avg_proxy_connect_ms` when that phase was measured. Probe records include `target`, peer `address`, `proxied`, `success`, `duration_ms`, `dns_ms` and available `phases_ms`. HTTP results can include `status` and `bytes`. Errors are categories such as `timeout` or `refused`. Summary fields include `success_rate` (0–100), `avg_dns_ms`, `samples`, `p95_ms` and `jitter_ms`. Missing percentiles and jitter are `null`. Comparison records include a `label`. Reported target URLs omit credentials, query strings and fragments.

### Use in scripts

Normal mode exits successfully after printing the results, even if every probe failed. Invalid arguments return a nonzero exit code. Use `--check` for a single TCP connection, HTTP **200** by default, or a valid WebSocket handshake. Text checks succeed silently with exit code 0 and fail with a diagnostic and code 1. Both JSON formats emit one `check` record with the same exit codes. Omit `-c`, `-t` and comparisons in check mode.

```sh
if tcping --check -T 2s http://localhost:9000/health; then
  echo "Service is ready"
fi
tcping --check --expect-status 200,204 --max-time 500ms -T 2s https://example.com/health
tcping --check --cert-expire-days 15 --format json https://example.com/
```

All supplied check rules must pass. `--max-time` evaluates the completed probe's total duration, while `-T` stops a probe at the timeout. Certificate checks require HTTPS or WSS and apply to the verified server certificate. A policy failure can have `connected: true` and `success: false`.

## Options

| Flag | Meaning |
| --- | --- |
| `-c, --counter` | Number of probes, default 4. Zero runs continuously. |
| `-t, --continuous` | Run until interrupted, equivalent to `-c 0`. |
| `-I, --interval` | Delay between probes, default `1s`. |
| `-T, --timeout` | Time limit per probe, default `1s`. |
| `-4, --ipv4` / `-6, --ipv6` | Restrict dialing to one address family. |
| `-D, --dns-server` | DNS server address, repeatable. Default port 53. |
| `-q, --quiet` | Print only the summary. |
| `--dual-stack` | Compare IPv4 and IPv6 concurrently. |
| `--compare-dns` | Compare at least two distinct `-D` resolvers. |
| `--compare-direct` | Compare the explicit proxy with a direct connection. |
| `--direct` | Bypass environment proxies. Incompatible with `-x`. |
| `--source-ip` / `--interface` | Choose a local IP or select one from an interface. |
| `--target-ip` | Connect to a specified IP while retaining the target hostname. |
| `--format` | `text` (default), `json` or `jsonl`. |
| `--stats` | Print detailed statistics. Enabled automatically for comparisons. |
| `--timestamp` | Timestamp each text probe. |
| `--check` | Check one TCP connection, HTTP response or WebSocket handshake. |
| `--expect-status` | Accepted HTTP status codes for `--check`, comma-separated. |
| `--max-time` | Maximum total duration for `--check`. |
| `--cert-expire-days` | Minimum remaining validity in days for an HTTPS/WSS check. |
| `--meta` | Show phase timings and inspect the certificate in TCP mode. |
| `-H, --header` | HTTP or WebSocket header in `Name: value` form, repeatable. |
| `--http2` / `--http3` | Require HTTP/2 or HTTP/3 over HTTPS. |
| `--http-method` | HTTP method, default `GET`. |
| `--user-agent` | HTTP User-Agent, default `tcping`. |
| `-x, --proxy` | Proxy URL for TCP, HTTP(S) or WebSocket probes. Supports `http`, `https` and `socks5`. |
| `-v, --version` / `-h, --help` | Show build information or help. |

Durations must be positive. Use Go duration units such as `250ms` or `1.5s`. A bare integer is interpreted as milliseconds.

## Development

Tests use loopback servers and do not require public sites. The integration suite builds and runs the CLI. IPv6 cases skip when IPv6 loopback is unavailable.

```sh
make test          # Unit tests with coverage
make integration   # End-to-end CLI tests
make race          # Race detector and coverage.out
make check         # Formatting, go vet and module verification
```

Without Make, run `go test ./...` and `go test -tags=integration ./integration`. For a local Apple Silicon build, use `GOOS=darwin GOARCH=arm64 make release`. Archives are written to `build/`.

[Build](.github/workflows/build.yaml) tests pushes and pull requests on Linux, macOS and Windows. Pull requests and pushes to `master` also build and verify Linux and macOS ARM64 archives. A manual run builds all platforms. Pushing a version tag such as `v1.2.3` publishes the archives and `SHA256SUMS` after the checks pass.

After a stable release, CI generates `tcping-go.rb` from the latest macOS and Linux amd64 and arm64 release digests. Updating the tap requires the repository secret `HOMEBREW_TAP_TOKEN` with Contents read/write access to `cloverstd/homebrew-tap`. To preview the formula locally, run `gh api repos/cloverstd/tcping/releases/latest | python3 scripts/homebrew.py`.

## License

[MIT](LICENSE). Inspired by [tcping.exe](https://elifulkerson.com/projects/tcping.php).
