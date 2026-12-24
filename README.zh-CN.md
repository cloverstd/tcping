# tcping

[English](README.md) · [下载发行版](https://github.com/cloverstd/tcping/releases) · [查看构建](https://github.com/cloverstd/tcping/actions/workflows/build.yaml)

`tcping` 用来测量 TCP 建连、HTTP 请求和 WebSocket 握手耗时。每次探测都会新建连接，无需 ICMP 或管理员权限。

```sh
tcping example.com 443                      # 443 端口能否建立 TCP 连接
tcping --meta https://example.com/          # 查看 HTTPS 各阶段耗时
tcping --check http://localhost:9000/health # 检查服务是否返回 200
```

## 安装

Homebrew 用户可用 `brew info cloverstd/tap/tcping-go` 查看本项目配方的版本和架构，再执行 `brew install cloverstd/tap/tcping-go`。Homebrew 默认的 `tcping` 指向另一个同名工具。若两者发生冲突，请先检查 `type -a tcping` 和 `tcping --version`。本页描述的是源码版本，使用还未发布的参数时请从源码构建。

在 [Releases](https://github.com/cloverstd/tcping/releases) 下载对应系统和架构的压缩包，解压后将 `tcping` 放到 `PATH` 中的目录。Windows 下的文件名是 `tcping.exe`。

从 v0.2.0 开始，64 位 ARM Linux 请下载 `tcping-linux-arm64-<版本>.tar.gz`，Apple Silicon Mac 请下载 `tcping-darwin-arm64-<版本>.tar.gz`。可用同一发行版的 `SHA256SUMS` 校验下载文件。

从源码构建需要 [Go 1.27.5](https://go.dev/dl/) 或更高版本。GitHub Actions 按 [go.mod](go.mod) 中的版本执行测试和发布构建。在仓库根目录执行以下命令。

```sh
go build -o tcping .
./tcping --help
```

也可以执行 `go install .`，安装到 `GOBIN` 指定的目录，默认是 `$(go env GOPATH)/bin`。

## 选择探测方式

```text
tcping [参数] 主机名或URL [端口]
```

| 目标 | 测量内容 | 默认端口 |
| --- | --- | --- |
| `example.com`、`tcp://example.com` | DNS 解析与 TCP 建连 | 80 |
| `http://example.com/health` | 完成 HTTP 请求，包含读取响应体 | 80 |
| `https://example.com/health` | 完成 HTTPS 请求，包含证书验证和读取响应体 | 443 |
| `ws://example.com/ws` | 完成 WebSocket 握手 | 80 |
| `wss://example.com/ws` | 完成 WebSocket 握手，包含 TLS 证书验证 | 443 |

单独传入的端口会覆盖目标中的端口。`tcping example.com 443` 只测 TCP 建连。要发送 HTTPS 请求，请写出 `https://`。

### IPv4 和 IPv6

默认由 Go 选择可用地址。用 `-4` 或 `-6` 限定地址族，也可以用 `--dual-stack` 同时测试两者。IPv6 地址可以直接写，端口另传。地址和端口写在一起时，给 IPv6 地址加方括号。建议用引号防止命令行解释方括号。

```sh
tcping -4 example.com 443
tcping -6 example.com 443
tcping ::1 9000
tcping '[::1]:9000'
tcping 'http://[::1]:9000/health'
```

### 并行对比

```sh
tcping --dual-stack -c 20 example.com 443
tcping --compare-dns -D 1.1.1.1 -D 8.8.8.8 -c 10 example.com 443
tcping --compare-direct -x http://127.0.0.1:3128 --meta https://example.com/
```

每次选择一种对比方式。各组并行运行，独立计数、超时和等待。例如，`--dual-stack -c 20` 会对 IPv4 和 IPv6 各探测 20 次。每条结果都带有分组标签，结束后按配置顺序打印各组的详细统计。只看汇总可加 `-q`。

- 双栈对比和 DNS 对比都要求直连域名。DNS 对比会为每个不同的解析服务器执行完整探测。比较解析耗时看 **Average DNS**，比较端到端耗时看 **Average**。Go 解析器可能直接使用本机 hosts 记录，建议选择需要实际查询的域名。
- `--compare-direct` 会同时通过 `-x` 代理和直连发送请求，两条路径都会携带自定义请求头。请确认允许直连后再使用。代理失败不会自动触发直连重试。

### 选择源地址或目标 IP

```sh
tcping --source-ip 127.0.0.1 localhost 9000
tcping --interface eth0 -4 example.com 443
tcping --target-ip 192.0.2.10 https://api.example.com/health
```

请将示例中的网卡名和地址替换为实际值。`--source-ip` 和 `--interface` 二选一。后者从网卡上选择源 IP，默认优先 IPv4。在 Linux 和 macOS 上还会将套接字绑定到该网卡，受限环境可能拒绝此操作。其他系统的实际出口网卡由操作系统的路由表决定。这些设置作用于到服务或代理的连接。进行双栈对比时，请选择同时有 IPv4 和 IPv6 地址的网卡。

`--target-ip` 直接连接指定 IP，保留原域名用于 HTTP Host、TLS SNI 和证书校验。此时会跳过目标 DNS 解析，不能与 `-D`、代理、双栈对比或 DNS 对比组合使用。

### 连续探测与汇总

```sh
tcping -q -c 10 -I 250ms -T 2s localhost 9000
tcping -t -I 5s https://example.com/
```

默认探测 4 次，每次超时 1 秒。一次探测结束后等待 1 秒，再开始下一次。按 **Ctrl+C** 停止并打印汇总，被中断的那一次不计入统计。

### HTTP 版本和 WebSocket 检查

```sh
tcping --http2 --meta -H 'Accept: application/json' -H 'X-Client: monitor' https://example.com/
tcping --http3 --meta -T 3s https://example.com/
tcping --check -H 'Origin: https://example.com' wss://example.com/ws
```

对 HTTPS 地址可显式要求 HTTP/2 或 HTTP/3。服务不支持指定版本时探测失败。HTTP/3 选择首个符合地址族要求的解析结果，通过 UDP 直连并使用 QUIC，握手耗时显示为 `quic`。请使用支持对应协议的服务地址。

WebSocket 探测会用 HTTP/1.1 GET 发起升级请求，验证 101 响应和握手头后关闭连接，不发送应用消息。升级和握手所需的请求头由 tcping 自动生成。可用 `-H` 指定 `Origin` 或提供子协议。请避免在他人可见的命令行中传递密钥。

### 代理

```sh
tcping --http-method HEAD --user-agent my-monitor https://example.com/
tcping -x http://127.0.0.1:3128 https://example.com/
tcping -x socks5://127.0.0.1:1080 https://example.com/
tcping example.com 443 -x socks5://127.0.0.1:1080
tcping --check example.com 443 -x http://127.0.0.1:3128
```

TCP 探测默认直连。指定 `-x` 后，代理负责解析目标主机名。只有 SOCKS5 或 HTTP(S) CONNECT 成功建立隧道，TCP 检查才算成功。耗时包括代理握手，代理拒绝时不会回退到直连。HTTPS 代理的证书会被验证。

未指定 `-x` 或 `--direct` 时，HTTP(S) 和 WebSocket 探测遵循 Go 对 `HTTP_PROXY`、`HTTPS_PROXY` 和 `NO_PROXY` 的处理规则。若环境代理生效，要求直连的功能需要显式传入 `--direct`。使用代理时，对端地址、DNS 耗时以及 `-4`、`-6` 和 `-D` 设置描述的是到代理服务器的连接。

TCP 探测默认显示代理各阶段耗时。HTTP(S) 和 WebSocket 探测可用 `--meta` 查看。`proxy_connect` 表示连接代理的 TCP 耗时，`proxy_tls` 表示与代理的 TLS 握手耗时，`tunnel` 表示 SOCKS5 或 CONNECT 隧道协商耗时。隧道协商期间可能包含代理内部的 DNS 解析和上游建连，客户端无法分别计时。`tls` 表示与目标服务的握手耗时。

## 读懂输出

TCP 探测默认分开显示 DNS 解析与 TCP 建连耗时。下面的本地测试中，首次解析耗时约 76 ms，两次建连都不到 0.2 ms。

```text
Ping tcp://service.test.:34073(127.0.0.1:34073) connected - time=76.114644ms dns=75.949341ms connect=161.368µs
Ping tcp://service.test.:34073(127.0.0.1:34073) connected - time=641.556µs dns=544.415µs connect=94.426µs
```

- `time` 为探测总耗时，`dns` 为解析耗时，直接使用 IP 时为零。`connect` 为 TCP 建连尝试的耗时，不含 DNS 解析、TLS 握手和隧道协商。
- TCP 汇总在总耗时之外列出平均解析耗时 **Average DNS** 和平均建连耗时 **Average TCP connect**，使用 `-q` 时也能看到。建连平均值包含连接被拒绝等失败尝试。如果 DNS 解析失败，未发起建连，该次探测就不计入建连平均值。
- 使用 `-x` 时，到代理的建连耗时显示为 `proxy_connect`，平均值为 **Average proxy connect**。透明代理可能在本地完成 TCP 握手，此时 `connect` 只反映到本地代理的耗时。可用 `tcping --meta https://example.com/` 进一步查看 TLS 握手和等待首字节的耗时。

以下是对本地 HTTP 服务运行 `-c 1 --meta` 的示例结果。

```text
Ping http://127.0.0.1:40579/health(127.0.0.1) connected - time=789.855µs dns=0s bytes=2 status=200
 connect=81.302µs request=92.86µs wait_response=405.843µs response_body=73.515µs

Ping statistics http://127.0.0.1:40579/health
    1 probes sent.
    1 successful, 0 failed.
Approximate trip times:
    Minimum = 789.855µs, Maximum = 789.855µs, Average = 789.855µs
```

- 总耗时的最小值、最大值和平均值包含已完成的成功和失败探测。
- HTTP 探测不跟随重定向。只要完整读到响应，即使状态码是 404 或 500，也会显示 `connected`。非空响应体会显示 `bytes`。
- HTTP 模式的 `--meta` 会列出建连、TLS 握手（如有）、写请求、等待首字节和读取响应体的耗时。
- TCP 模式的 `--meta` 会在同一条连接上尝试 TLS 握手，并计入总耗时。它可以查看过期或自签名证书。需要验证证书是否受信任时，请使用 HTTPS 模式。
- 在终端中，失败标记会显示为红色。设置 `NO_COLOR=1` 可关闭颜色。重定向到文件或管道时输出纯文本。

### 统计和结构化输出

```sh
tcping --stats --timestamp -c 100 example.com 443
tcping --format json --dual-stack -c 10 example.com 443
tcping --format jsonl -t -I 5s https://example.com/ > probes.jsonl
```

`--stats` 增加成功率、延迟分位数、抖动、连续失败次数、错误分类和恢复记录。总耗时和 DNS 耗时的平均值均包含已完成的失败探测。P50、P95、P99 按最近至多 4,096 次成功探测计算，采用最近秩法，解读高分位数时请留意样本量。抖动取整个运行期间相邻两次成功探测的耗时差绝对值的平均值，不跨越失败探测。中断从首次观察到失败算到恢复成功，尚未恢复时算到最后一次观察到失败。

| 格式 | 输出 |
| --- | --- |
| `text` | 逐次结果和汇总。加 `--timestamp` 可显示每次探测完成时的 UTC 时间。 |
| `json` | 单个汇总对象，对比模式下为各组汇总组成的数组。 |
| `jsonl` | 每次探测完成时输出一行 `probe`，结束后每组输出一行 `summary`。加 `-q` 仅输出汇总。 |

JSON 耗时统一用毫秒。TCP 探测通过 `dns_ms` 和 `phases_ms.connect` 分别报告解析与建连耗时，使用 `-x` 时建连字段为 `phases_ms.proxy_connect`。汇总仅在测到相应阶段时包含 `avg_connect_ms` 或 `avg_proxy_connect_ms`。探测记录包含 `target`、对端 `address`、是否经过代理 `proxied`、结果 `success`、`duration_ms`、`dns_ms` 和实际采集到的 `phases_ms`。HTTP 结果还可包含 `status` 和 `bytes`。错误按 `timeout`、`refused` 等类别输出。汇总字段包括 `success_rate`（0–100）、`avg_dns_ms`、`samples`、`p95_ms` 和 `jitter_ms`。无法计算的分位数和抖动为 `null`。对比模式的记录带有 `label`。输出的目标 URL 会移除用户凭据、查询参数和片段。

### 在脚本中判断服务是否可用

普通模式只要正常完成统计，即使所有探测均失败，退出码仍为 0。参数错误会返回非零退出码。脚本可用 `--check` 执行一次检查。默认要求 TCP 建连成功、HTTP 返回 **200** 或 WebSocket 握手有效。文本模式成功时无输出并返回 0，失败时输出诊断信息并返回 1。两种 JSON 格式均输出一条 `check` 记录，退出码规则相同。检查模式不能与 `-c`、`-t` 或对比参数组合使用。

```sh
if tcping --check -T 2s http://localhost:9000/health; then
  echo "服务已就绪"
fi
tcping --check --expect-status 200,204 --max-time 500ms -T 2s https://example.com/health
tcping --check --cert-expire-days 15 --format json https://example.com/
```

所有指定的规则都必须通过。`--max-time` 判断已完成探测的总耗时是否达标，`-T` 用来终止超时的探测。证书有效期检查仅适用于 HTTPS 或 WSS，会检查已经过验证的服务端证书。即使 `connected: true`，也可能因规则未通过而返回 `success: false`。

## 参数

| 参数 | 说明 |
| --- | --- |
| `-c, --counter` | 探测次数，默认 4，设为 0 时持续探测 |
| `-t, --continuous` | 持续探测，等同于 `-c 0` |
| `-I, --interval` | 两次探测之间的等待时间，默认 `1s` |
| `-T, --timeout` | 每次探测的超时时间，默认 `1s` |
| `-4, --ipv4` / `-6, --ipv6` | 只用 IPv4 或 IPv6 建连 |
| `-D, --dns-server` | 指定 DNS 服务器，可重复，默认端口 53 |
| `-q, --quiet` | 仅打印汇总 |
| `--dual-stack` | 并行对比 IPv4 和 IPv6 |
| `--compare-dns` | 对比至少两个不同的 `-D` 解析服务器 |
| `--compare-direct` | 对比指定代理与直连 |
| `--direct` | 忽略环境代理，不能与 `-x` 同时使用 |
| `--source-ip` / `--interface` | 指定源 IP，或从指定网卡选择源地址 |
| `--target-ip` | 连接指定 IP，保留原域名 |
| `--format` | `text`（默认）、`json` 或 `jsonl` |
| `--stats` | 打印详细统计，对比模式自动启用 |
| `--timestamp` | 为每条文本探测结果添加时间戳 |
| `--check` | 单次检查 TCP 连接、HTTP 响应或 WebSocket 握手 |
| `--expect-status` | 检查时接受的 HTTP 状态码，用英文逗号分隔 |
| `--max-time` | 检查通过所允许的最大总耗时 |
| `--cert-expire-days` | 检查 HTTPS 或 WSS 时要求证书至少剩余的有效天数 |
| `--meta` | 显示各阶段耗时，TCP 模式还会查看证书 |
| `-H, --header` | HTTP 或 WebSocket 请求头，格式为 `Name: value`，可重复 |
| `--http2` / `--http3` | 要求 HTTPS 请求使用 HTTP/2 或 HTTP/3 |
| `--http-method` | HTTP 请求方法，默认 `GET` |
| `--user-agent` | HTTP User-Agent，默认 `tcping` |
| `-x, --proxy` | TCP、HTTP(S) 或 WebSocket 探测使用的代理地址，支持 `http`、`https` 和 `socks5` |
| `-v, --version` / `-h, --help` | 显示构建信息或帮助 |

时间参数必须为正值，可以写成 `250ms`、`1.5s` 等 Go 时长格式。不带单位的整数按毫秒处理。

## 开发与构建

测试使用本地回环服务，无需访问外部网站。集成测试会编译并执行真实命令。系统没有 IPv6 回环接口时会跳过对应测试。

```sh
make test          # 单元测试和覆盖率
make integration   # 命令行集成测试
make race          # 竞态检测并生成 coverage.out
make check         # 格式、go vet 和依赖校验
```

没有 Make 时，可以直接运行 `go test ./...` 和 `go test -tags=integration ./integration`。在本地运行 `GOOS=darwin GOARCH=arm64 make release` 可为 Apple Silicon 构建压缩包，产物位于 `build/`。

[Build 工作流](.github/workflows/build.yaml) 对推送和 PR 在 Linux、macOS、Windows 上执行测试。PR 和 `master` 推送还会构建并校验 Linux 和 macOS 的 ARM64 压缩包。手动触发时会构建所有平台。推送形如 `v1.2.3` 的版本标签后，检查通过才会发布压缩包和 `SHA256SUMS` 校验文件。

发布稳定版本后，工作流会读取最新发行版中 macOS 和 Linux 的 amd64、arm64 包摘要，生成 `tcping-go.rb`。只有配置了对 `cloverstd/homebrew-tap` 具备 Contents 读写权限的仓库密钥 `HOMEBREW_TAP_TOKEN` 才会写回配方。可用 `gh api repos/cloverstd/tcping/releases/latest | python3 scripts/homebrew.py` 在本地查看配方。

## 许可证

[MIT](LICENSE)。项目灵感来自 [tcping.exe](https://elifulkerson.com/projects/tcping.php)。
