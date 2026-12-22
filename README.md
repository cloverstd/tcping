# tcping

[简体中文](README.zh-CN.md) · [Releases](https://github.com/cloverstd/tcping/releases) · [Builds](https://github.com/cloverstd/tcping/actions/workflows/build.yaml)

`tcping` measures how long it takes to open a TCP connection or complete an HTTP request. Each probe opens a fresh connection. It works without ICMP or administrator privileges.

```sh
tcping example.com 443                     # Can I open this port?
tcping --meta https://example.com/         # Where did the request spend its time?
tcping --check http://localhost:9000/health # Did this endpoint return 200?
```

## Install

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

A separate port argument overrides the port in the target. A bare host on port 443 still uses TCP. Include `https://` to make an HTTPS request.

### IPv4 and IPv6

By default Go chooses a reachable address. To compare the two families on a dual-stack host, run two commands. For an IPv6 literal, pass the port separately or bracket the address when including the port. Quote brackets in shells that expand them.

```sh
tcping -4 example.com 443
tcping -6 example.com 443
tcping ::1 9000
tcping '[::1]:9000'
tcping 'http://[::1]:9000/health'
```

### Repeated probes

```sh
tcping -q -c 10 -I 250ms -T 2s localhost 9000
tcping -t -I 5s https://example.com/
```

The default is four probes. Each probe has a one-second timeout, followed by a one-second pause before the next one. Press **Ctrl+C** to stop and print the summary. An interrupted probe is excluded from the totals.

### HTTP and proxies

```sh
tcping --http-method HEAD --user-agent my-monitor https://example.com/
tcping -x http://127.0.0.1:3128 https://example.com/
tcping -x socks5://127.0.0.1:1080 https://example.com/
tcping example.com 443 -x socks5://127.0.0.1:1080
tcping --check example.com 443 -x http://127.0.0.1:3128
```

TCP probes connect directly by default. With `-x`, the proxy resolves the target hostname. A TCP check succeeds when SOCKS5 or HTTP(S) CONNECT establishes the tunnel. The timing includes proxy negotiation. A refusal fails the probe without retrying directly. HTTPS proxy certificates are verified.

HTTP(S) probes follow Go's `HTTP_PROXY`, `HTTPS_PROXY` and `NO_PROXY` rules unless you supply `-x`. With a proxy, the peer address, DNS timing and the `-4`, `-6` and `-D` options refer to the connection to the proxy.

## Read the results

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

- `time` includes DNS when a lookup occurs. `dns` reports the lookup separately. The summary includes the durations of completed failures and successes.
- HTTP probes report the first response without following redirects. A complete response counts as connected even for a 404 or 500. `bytes` appears for nonempty response bodies.
- HTTP `--meta` adds TCP connect, TLS (when used), request write, first-byte wait and response body timings.
- TCP `--meta` attempts a TLS handshake on the same connection and includes it in `time`. It can display expired or self-signed certificates. Use HTTPS to check certificate trust.
- Failures are highlighted in a terminal. Set `NO_COLOR=1` to disable color. Redirected output stays plain.

### Use in scripts

Normal mode exits successfully after printing the results, even if every probe failed. Invalid arguments return a nonzero exit code. Use `--check` for a single probe with a scriptable result. It exits silently with code 0 on TCP success or HTTP **200**, and returns code 1 with a diagnostic on failure. Omit `-c` and `-t` in this mode.

```sh
if tcping --check -T 2s http://localhost:9000/health; then
  echo "Service is ready"
fi
```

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
| `--check` | Run one TCP or HTTP 200 check. |
| `--meta` | Show TCP certificate details or HTTP timings. |
| `--http-method` | HTTP method, default `GET`. |
| `--user-agent` | HTTP User-Agent, default `tcping`. |
| `-x, --proxy` | Proxy URL for TCP and HTTP(S) probes. Supports `http`, `https` and `socks5`. |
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

## License

[MIT](LICENSE). Inspired by [tcping.exe](https://elifulkerson.com/projects/tcping.php).
