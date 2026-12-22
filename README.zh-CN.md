# tcping

[English](README.md) · [下载发行版](https://github.com/cloverstd/tcping/releases) · [查看构建](https://github.com/cloverstd/tcping/actions/workflows/build.yaml)

`tcping` 用来测量 TCP 建连和 HTTP 请求耗时。每次探测都会新建连接，无需 ICMP 或管理员权限。

```sh
tcping example.com 443                      # 443 端口能否建立 TCP 连接
tcping --meta https://example.com/          # 查看 HTTPS 各阶段耗时
tcping --check http://localhost:9000/health # 检查服务是否返回 200
```

## 安装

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

单独传入的端口会覆盖目标中的端口。`tcping example.com 443` 只测 TCP 建连。要发送 HTTPS 请求，请写出 `https://`。

### IPv4 和 IPv6

默认由 Go 选择可用地址。对双栈域名分别指定 `-4` 和 `-6`，即可比较两种网络的结果。IPv6 地址可以直接写，端口另传。地址和端口写在一起时，给 IPv6 地址加方括号。建议用引号防止命令行解释方括号。

```sh
tcping -4 example.com 443
tcping -6 example.com 443
tcping ::1 9000
tcping '[::1]:9000'
tcping 'http://[::1]:9000/health'
```

### 连续探测与汇总

```sh
tcping -q -c 10 -I 250ms -T 2s localhost 9000
tcping -t -I 5s https://example.com/
```

默认探测 4 次，每次超时 1 秒。一次探测结束后等待 1 秒，再开始下一次。按 **Ctrl+C** 停止并打印汇总，被中断的那一次不计入统计。

### HTTP 与代理

```sh
tcping --http-method HEAD --user-agent my-monitor https://example.com/
tcping -x http://127.0.0.1:3128 https://example.com/
tcping -x socks5://127.0.0.1:1080 https://example.com/
tcping example.com 443 -x socks5://127.0.0.1:1080
tcping --check example.com 443 -x http://127.0.0.1:3128
```

TCP 探测默认直连。指定 `-x` 后，代理负责解析目标主机名。只有 SOCKS5 或 HTTP(S) CONNECT 成功建立隧道，TCP 检查才算成功。耗时包括代理握手，代理拒绝时不会回退到直连。HTTPS 代理的证书会被验证。

未指定 `-x` 时，HTTP(S) 探测遵循 Go 对 `HTTP_PROXY`、`HTTPS_PROXY` 和 `NO_PROXY` 的处理规则。使用代理时，对端地址、DNS 耗时以及 `-4`、`-6` 和 `-D` 设置描述的是到代理服务器的连接。

## 读懂输出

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

- `time` 是本次探测总耗时，已包含发生的 DNS 解析。`dns` 单独列出解析耗时。汇总的最小值、最大值和平均值包含已完成的成功和失败探测。
- HTTP 探测不跟随重定向。只要完整读到响应，即使状态码是 404 或 500，也会显示 `connected`。非空响应体会显示 `bytes`。
- HTTP 模式的 `--meta` 会列出建连、TLS 握手（如有）、写请求、等待首字节和读取响应体的耗时。
- TCP 模式的 `--meta` 会在同一条连接上尝试 TLS 握手，并计入总耗时。它可以查看过期或自签名证书。需要验证证书是否受信任时，请使用 HTTPS 模式。
- 在终端中，失败标记会显示为红色。设置 `NO_COLOR=1` 可关闭颜色。重定向到文件或管道时输出纯文本。

### 在脚本中判断服务是否可用

普通模式只要正常完成统计，即使所有探测均失败，退出码仍为 0。参数错误会返回非零退出码。脚本可用 `--check` 执行一次检查。TCP 建连成功或 HTTP 返回 **200** 时无输出并返回 0，失败时输出诊断信息并返回 1。请勿与 `-c` 或 `-t` 组合使用。

```sh
if tcping --check -T 2s http://localhost:9000/health; then
  echo "服务已就绪"
fi
```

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
| `--check` | 检查一次 TCP 连通性或 HTTP 状态是否为 200 |
| `--meta` | 显示 TCP 证书信息或 HTTP 各阶段耗时 |
| `--http-method` | HTTP 请求方法，默认 `GET` |
| `--user-agent` | HTTP User-Agent，默认 `tcping` |
| `-x, --proxy` | TCP 和 HTTP(S) 探测使用的代理地址，支持 `http`、`https` 和 `socks5` |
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

## 许可证

[MIT](LICENSE)。项目灵感来自 [tcping.exe](https://elifulkerson.com/projects/tcping.php)。
