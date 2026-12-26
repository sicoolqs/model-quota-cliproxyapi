# AGENTS.md

本文件供 AI 编码代理（OpenCode 等）在本仓库工作时遵循。

## 构建与交叉编译原则

本工程是 CLIProxyAPI 的原生动态库插件（`import "C"` + `-buildmode=c-shared`），**任何平台产物都必须 CGO 编译**，且交叉编译目标必须与宿主运行环境的 libc 匹配。

### 基本规则

1. **CGO 必须显式开启**：`CGO_ENABLED=1`（Windows 环境 `go env` 默认为 0，cgo 源文件会被静默排除，导致 `undefined` 等诡异编译错误，连 `go test ./...` 也需要）。
2. **产物格式由目标平台决定**：Windows→`.dll`，Linux→`.so`，macOS→`.dylib`。
3. **构建命令**（本机构建）：
   ```powershell
   $env:CGO_ENABLED = "1"
   go build -buildvcs=false -trimpath -buildmode=c-shared -ldflags "-s -w" -o "dist\model-quota-cliproxyapi.dll" .
   ```
   生成后删除 `-buildmode=c-shared` 附带的 `.h` 文件。

### Windows 上交叉编译 Linux/macOS 产物：必须用 zig cc

MinGW-w64 只能产出 Windows PE 格式（`.dll`），无法产出 Linux ELF / macOS Mach-O。本机以 zig 作为交叉 C 工具链（`D:\Work\zig\zig.exe`，无需加入 PATH，编译时显式引用）：

```powershell
# Linux x64（glibc 基线 2.17，兼容绝大多数发行版）
$env:CGO_ENABLED = "1"; $env:GOOS = "linux"; $env:GOARCH = "amd64"
$env:CC = "D:\Work\zig\zig.exe cc -target x86_64-linux-gnu.2.17"
go build -buildvcs=false -trimpath -buildmode=c-shared -ldflags "-s -w" -o "dist\model-quota-cliproxyapi.so" .

# macOS（如需）
$env:CC = "D:\Work\zig\zig.exe cc -target x86_64-macos"    # Intel
$env:CC = "D:\Work\zig\zig.exe cc -target aarch64-macos"   # Apple Silicon
```

**CPU 基线说明**：CLIProxyAPI 官方要求发布型 c-shared 构建钉住基线指令集（`GOAMD64=v1 CGO_CFLAGS="-march=x86-64"`，防 CI runner 新默认指令集在老 CPU 上 SIGILL）——`scripts/ci-build.sh` 已按此实现（gcc/clang 链路）。**本地 zig 构建不要设置 `CGO_CFLAGS`**：zig cc 不识别 gcc 风格取值（实测报 `unknown CPU: 'x86'`），且 zig 的 `-target` 三元组本身就钉在基线 CPU（x86_64 v1），天然满足要求。

### ⚠️ 关键约束：`cliproxy_plugin_init` / `shutdown` 必须保持无副作用

自 CLIProxyAPI `dde469d`（2026-11-03）起，Linux 宿主在真实加载插件前会先启动**预检子进程**（preflight probe）：`dlopen` 插件副本 → dlsym `cliproxy_plugin_init` → 以**桩 host API**（`call` 恒返回错误码 1、`free_buffer` 空操作、`host_ctx` 为 NULL）调用 init → 返回 0 时再调用 `shutdown()` → 子进程退出后才在主进程正式加载。

因此 `cliproxy_plugin_init` 与 `cliproxyPluginShutdown` **禁止**：发起宿主回调、启动 goroutine、做耗时初始化或任何依赖宿主可用性的操作。当前实现（仅保存指针 + 填充结构体）符合要求，修改时必须维持。

### ⚠️ 关键教训：glibc vs musl 必须与宿主镜像匹配

- **默认用 glibc 目标（`x86_64-linux-gnu.2.17`）**：Debian/Ubuntu/CentOS 等主流镜像都是 glibc，运行时只认带版本号的 `libc.so.6`。
- **禁止默认用 musl 目标**：musl 产物依赖无版本号的 `libc.so`，该文件在 glibc 系统上只存在于 `libc6-dev` 开发包，运行时 dlopen 直接报错：
  ```
  dlopen .../model-quota-cliproxyapi.so: libc.so: cannot open shared object file: No such file or directory
  ```
  这是本项目实际踩过的坑（CPA 官方 Docker 镜像为 glibc）。
- 只有确认宿主是 Alpine（musl 系统）时才用 `-target x86_64-linux-musl`。拿不准时请用户先在容器内执行 `cat /etc/os-release` 确认。

### 产物验证（zig 0.17 的 objdump 是占位实现，不可用）

用字节级检查代替：

```powershell
$bytes = [System.IO.File]::ReadAllBytes("dist\model-quota-cliproxyapi.so")
$text = [System.Text.Encoding]::ASCII.GetString($bytes)
# ELF 头：$bytes[4]=2 → ELF64；offset 16 (u16)=0x03 → ET_DYN 共享库；offset 18 (u16)=0x3E → x86-64
# libc 依赖：$text.Contains("libc.so.6`0") → glibc 产物正确
# musl 产物特征：精确匹配 "libc.so`0"（无版本号）
# 导出符号：检索 cliproxy_plugin_init / cliproxyPluginCall / cliproxyPluginFree / cliproxyPluginShutdown
```

### 代理环境注意

本机全局环境变量 `HTTP_PROXY`/`HTTPS_PROXY` 使用了 `https://` 方案，会导致 Git Credential Manager 报
`ServicePointManager 不支持具有 https 方案的代理` 而中断推送。需要 git 网络操作时，临时覆盖：

```powershell
$env:HTTP_PROXY = "http://127.0.0.1:7890"; $env:HTTPS_PROXY = "http://127.0.0.1:7890"
git push origin main
```

## CPA 版本适配与升级检查清单

本插件基于 CLIProxyAPI v8 插件体系（当前插件最后完成审计的基线：2026-12-25 `v8.1.38`）。适配新版 CPA 时按本清单重跑合规审计，审计完成后用新结论替换本节，只保留最新一次审计信息。

**2026-12-25（v8.1.38）审计结论**：`ABIVersion` 仍为 1；`SchemaVersionRawManagementResponse` 仍为 6；`SchemaVersion` 仍为 **16**（`sdk/pluginabi/types.go` 与 v8.1.35 的 SHA-256 完全相同：`B074204D3291D5CCA40F0D066AE722310A7DAC5653CE7CB5984933B1D3D36FE9`）。v8.1.36–v8.1.38 无任何 `plugin` 标题的提交，逐文件核对 `internal/pluginhost` 后仅两个非测试文件有变化，均不触及本插件路径：(1) `http_bridge.go`（+27/-1）新增 `hostUsageTransport`（`http.RoundTripper` 包装，调 `observer.ObserveHTTP(req)` 记录每次尝试的上游目标，对应 `feat(usage): expose observed upstream targets per attempt`）与 `hostHTTPClient.upstream` 字段——本插件走 `host.http.do` RPC 回调（`handleHostHTTPDo` 里 `newHTTPClientWithProxy(nil, ...)` 的 `upstream` 为 nil，回落到 `usage.UpstreamObserverFromContext(operation.ctx)`，管理回调上下文无 observer 注入，`observer == nil`，`client.Transport` 不包装，行为与 v8.1.35 一致）；即使将来带 observer 也只是只读观测请求 URL，不修改请求/响应/重定向；(2) `adapters_executors.go` 的 executor 流式路径把 `reporter.Upstream.WithContext(ctx)` 注入上下文并在 `buildExecutorRequestForCall` 传入 client——本插件不是 executor，不涉及。`management.go`、`loader_unix.go`、`loader_windows.go`、`host.go`、`rpc_schema.go`、`rpc_client.go`、`quota_provider.go`、`abi.go`、`http_operation_bridge.go`、`shadow*.go`、`platform.go`、`snapshot.go`、`stream_bridge.go` 全部逐字节一致；`sdk/pluginapi`、`sdk/pluginhost` 非测试文件无变化；`internal/api/server_management.go`、`api/server_management_v8.go`、`api/mux_listener.go`、`handlers/management/plugins.go` 逐字节一致，`handlers/management` 下仅 `api_tools.go` 与 `auth_files_provider_oauth.go` 有改动（与插件路由无关）。v8.1.36–v8.1.38 的其余改动为 Claude Opus/Sonnet 5.6 模型能力、Antigravity Unified OAuth、Claude CLI 指纹基线、Devin/Copilot 目录、translator/session 修复等，与本插件无关。ABI v2 状态不变：v1 入口仍是加载器回退目标，本插件继续走 v1 路径，**无需跟进**。**无需任何代码改造**。SDK 依赖已升级至 `v8.1.38`（实测 `go get` + `go mod tidy` + `CGO_ENABLED=1 go test ./...` 全绿，zig glibc 2.17 交叉编译通过；`go.mod` 除 CPA 版本行外无变化，`moego` 仍为 v0.1.0-alpha.6），`cpa-auto-update.env` 的 `EXPECTED_ABI=1` / `EXPECTED_SCHEMA=11` **无需调整**（ABI 未变；schema 16 的能力对本插件全部可选）。线上 v0.6.7 产物仍以 SDK v8.1.31 构建并正常服务，新基线随下次发版生效。

### 关于 `/v0/management` 的「废弃」注记（不要误读）

CPA 仓库 `AGENTS.md` 声称 `/v0/management` 已废弃——那**仅针对内核自身管理端点的维护策略**（v8 新功能只进 `/v8/management`，v0 冻结只修编译错误），不是移除。官方文档 `docs/management-api-v8.md` 明确 "The existing `/v0/management` API remains supported"。2026-12-13（v8.1.25）起 README 进一步公告：内置 `/v0/management` 端点计划于 **2027-01-01 00:00 UTC 退役**，需迁移到 `/v8/management`，但明确 **"Plugin-defined management endpoints and plugin resource paths are unaffected."**（插件自定义管理端点与插件资源路径不受影响）。

而**插件 Management API** 虽挂在同一前缀下，但属于 `internal/pluginhost` 子系统，是活跃维护的：

- `pluginhost/management.go` 的 `managementBasePath = "/v0/management"` 仍是插件路由注册的现行常量
- v8 的插件商店、插件配置（`/plugins/:id/config`）、插件额度（`/plugins/:id/quota`）端点全部挂在 `/v0/management` 组下
- 官方示例 `examples/plugin/management-api` 即此模式

**结论：插件路由继续挂 `/v0/management` 是正确且安全的。** 若未来 CPA 官方迁移插件路由前缀，本插件只需改两处：`main.go` 的 `matchPath` 前缀列表 + `resources/index.html` 里面板 `fetch` 的请求路径字符串。

### 升级新版 CPA 时的审计项

0. **SDK 依赖**：本插件依赖 `github.com/router-for-me/CLIProxyAPI/v8`（当前 `v8.1.38`），仅引入 `sdk/pluginabi`（未引入 `sdk/pluginabi/v2`）。注意 v8.0.77 起该包改用 `github.com/MoeForge/moego/json`（带来一个间接依赖，产物增大 ~0.3MB），其序列化结果经验证与标准库一致。ABI 版本、RPC 方法名、信封结构均取自该包常量，不再手写字符串。升级 CPA 基线时执行 `go get github.com/router-for-me/CLIProxyAPI/v8@<新版本> && go mod tidy`，并用 `sdk_test.go` 的线格式测试确认信封输出未变。
1. `sdk/pluginabi/types.go`：核对 `ABIVersion`（当前 1）与 `SchemaVersion`（当前 16；本插件声明 6，官方明确保留旧版本语义，`RawManagementResponse` 阈值仍为 6）是否变化；若变化需同步 `main.go` 的 `cliproxy_plugin_init` 与 `registrationPayload`
2. `internal/pluginhost/loader_*.go`：核对 C ABI 结构体与 `cliproxy_plugin_init` 符号名是否变化（v8.1.30 起加载器优先查找 `cliproxy_plugin_init_v2`，未找到则回退 v1）
3. `internal/pluginhost/rpc_schema.go`：核对方法名（`plugin.register` / `management.register` / `management.handle` / `host.http.*`）与 JSON 字段名（rpc 外壳小写 tag、pluginapi 结构体大写无 tag）是否变化
4. `internal/api/server_management.go`：确认插件路由的挂载与鉴权方式是否迁移
5. 关注新增能力是否值得采用：如 `quota_provider`（注意：其凭据模型绑定 CPA auth 体系，本插件的配置式 API Key 模型不匹配，宿主不会为其发起 `quota.fetch`，暂不采用——详见 2026-10 合规审计记录）

### 已知行为差异（勿重复排查）

- `host.http.do` 的请求体**没有 timeout 字段**，`timeout_ms` 会被宿主静默忽略。真实超时依赖 `host.http.operation_open` + 请求携带 `operation_id` + 超时后 `host.http.cancel`（已在 `hostbridge.go` 实现，旧版宿主自动降级为不可取消请求）
- `plugin.quiesce` 已显式处理（返回空成功信封）；即使不处理，宿主对含 "unknown method" 的错误信封也仅记 Debug 日志（`host.go` 的 `quiesceUnsupported`）
- `plugin.shutdown` 常量已加入 ABI（`MethodPluginShutdown`），但宿主（`v8.1.35` 与 `v8.1.38` 复核，`host.go` 自 v8.1.31 逐字节未变）仍无任何调用点，仅调用原生 `cliproxyPluginShutdown` 符号；插件已返回空成功信封做前向兼容
- 动态库卸载时宿主不 `dlclose`（Go c-shared 运行时不安全），仅逻辑断开并调用原生 shutdown；热重载使用 shadow 副本，替换源文件不受影响

## 功能实现要点

### 供应商查询
- 全部供应商查询在 `runQuotaQueries` 内各自 goroutine 并行，条目顺序固定为 glm → deepseek → opencode-go → opencode-zen → trae。
- 管理查询路由在途单飞（`main.go` 的 `querySingleFlight`）：并发到达的 `/query` 请求共享同一次在途结果，上游只打一轮；串行到达的请求各自发起新一轮查询，保持面板数据实时。GLM / DeepSeek / OpenCode 均为无状态单次 GET，无会话可缓存，不加结果 TTL 缓存（会改变实时语义）。
- OpenCode：`opencode_api_key` 同时查询 Go 套餐用量与 Zen 账户余额（MicroCents ÷ 1e8 = 美元）；后端条目与错误仍按 `opencode-go` / `opencode-zen` 区分，面板将两者合并为一张标题为 `OpenCode` 的卡片，卡片内分「Go 套餐」与「Zen 余额」两段展示，并收紧卡片内边距与间距降低高度。
- OpenCode Go 退订（或订阅到期后残留空记录）不是查询故障：`/zen/go/v1/usage` 返回 `403 + EntitlementError`，或 200 但三个窗口全零/无 `resetsAt`。这两种情况经 `balance.IsOpenCodeGoEntitlement` / `balance.ErrOpenCodeNoUsageData` 识别后，**不写进 `report.Errors`**，改为一条 `Notice: true` 的信息态条目（`balance.OpenCodeGoNotSubscribedEntries`），面板用 `.quota-row.notice` 虚线灰底 + `status-badge muted`（Go 未订阅）展示，合并卡片中的 Zen 余额不受影响。只有非 Entitlement 的 403（如 Cloudflare 拦截页）和真实网络/鉴权故障才进入错误区——`UpstreamError.Body` 保存响应体副本正是为了做这个区分，判断条件必须同时满足「403」与「响应体含 `EntitlementError`」。
- Trae Enterprise：`trae_console_email` + `trae_console_password` 登录 `POST /trae/gtm/tob/api/v1/account/login`，从 `Set-Cookie` 提取 `X-Cloudide-Tob-Session`，按 base URL + 邮箱缓存在进程内存；HTTP 401/403 或业务码 30010/30011/30017 时清除缓存并重登一次。登录经键级单飞互斥（`balance/trae.go` 的 `ensureTraeCookie` + `traeLoginGates`，对齐 trae-cliproxyapi `ensureConsoleCookie` 语义）：缓存缺失时并发查询串行化登录并共享同一次结果，不会重复发起登录请求；鉴权失败后的重登同样走该互斥，可能直接复用并发调用刚刷新的新 Cookie。
- Trae 只展示在役企业模型：控制台对停用/历史轮换模型返回 1 个单位（10,000 tokens）的占位额度，插件跳过 `token_quota < 2` 的条目；卡片展示 `config_name`，与 trae-cliproxyapi 的已发布模型集合一致。成员账号的用量位于 `user_usage_list[].model_usage_detail_list`（仅 `config_source=2`），跨用户累加。
- Trae `AI/` 前缀模型开关：配置字段 `trae_show_ai_models`（boolean，默认 `true` 保持历史行为）。设为 `false` 时 `ParseTraeQuota` 跳过 `label` 以 `AI/` 开头的在役模型；若全部在役模型都被隐藏，返回空条目且不报错（区别于响应中本就没有在役模型时的错误）。配置解析用 `*bool` 区分「未配置」与显式 `false`，判定入口为 `Config.ShowTraeAIModels()`。

### 配置密文
- `trae_console_password` 支持 `enc:v1:` 密文：AES-256-GCM，密钥由环境变量 `CPA_PLUGIN_SECRET_KEY` 经 SHA-256 派生（`internal/secretbox`）；明文值仍兼容。
- 生成密文：`printf '%s' 'password' | CPA_PLUGIN_SECRET_KEY='...' go run ./cmd/secretbox encrypt`。
- 解密发生在查询时；缺密钥或密钥错误只影响 Trae 卡片的错误提示，不影响其余供应商。

### 宿主 HTTP 桥
- `host.http.do` 支持 `body` 请求体字段；Trae 登录需要读取响应头，`hostbridge.go` 的 `hostHTTPDoWithHeaders` 返回上游响应头，生产实现见 `hostclient.go` 的 `DoHTTPWithHeaders`。

### 部署前提：必须使用启用插件的 CPA 构建

官方 `v8.1.22` Release 说明明确：

- 默认 Linux 产物（`CLIProxyAPI_<version>_linux_<arch>.tar.gz`）**支持动态库插件**，且以 **GLIBC 2.17** 为基线编译——与本插件 glibc 2.17 构建目标一致。
- `_no-plugin` 变体（面向 musl/OpenWrt 等）**不支持动态库插件**；FreeBSD arm64 产物同样不支持。
- 因此部署前须确认宿主为「支持插件」的 CPA 构建；若宿主是 Alpine/musl 环境，需使用支持插件的 glibc 兼容构建（如官方默认 Linux 产物 + 兼容层），并改用 musl 目标另编插件。

## 图标内嵌规范（必须遵守）

**原则：插件对外呈现的所有图标都必须内嵌在插件产物里，禁止引用任何外部托管地址（GitHub raw、CDN、图床等）。** 实现方式参照同级目录 `trae-cliproxyapi` / `opencode-cliproxyapi` 的 `internal/logo` 包。新增或更换图标、修改面板、调整注册元数据时逐条对照本节，违反的改动不得提交。

### 为什么要内嵌

- 管理面板（CPAMC）把注册元数据的 `metadata.Logo` **原样写进 `<img src>`，由用户浏览器加载**。写成外链，图标能否显示就取决于用户浏览器能否访问托管站点：离线、GitHub 不可达、文件被移动或改名时都会裂图（面板回落为通用插头图标）。
- 宿主下发插件列表前会用 `html.EscapeString` 转义 `logo`、`metadata.logo`、`metadata.name` 等字段（CPA `internal/api/handlers/management/plugins.go` → `htmlsanitize.String`），面板对这些字段不做实体解码。

### 约束

1. **插件列表图标 `metadata.Logo`**：只能取 `internal/logo` 包的 `logo.URL`——`//go:embed logo.svg` 读入素材，再 base64 编码为 `data:image/svg+xml;base64,…`。禁止写回 `https://raw.githubusercontent.com/...` 之类的外部网址，也禁止内联 SVG 原文（原文里的 `< > & " '` 会被宿主转义成实体而损坏图片；base64 字符集不含这些字符）。
2. **素材 `internal/logo/logo.svg`**：必须正方形（面板图标容器为 40×40、移动端 36×36，`img` 为 `object-fit: cover`，非方形会被裁切）；必须自带不透明底板（面板不做深色主题反色，透明底上的图形在深色主题下不可见）；不得引用外部资源，不得含脚本。更换图标只需替换该文件，测试会校验以上约束。该文件经 `go:embed` 逐字节内嵌，换行由 `.gitattributes` 钉为 LF，不要改动。
3. **面板 `resources/index.html` 中的图标**：供应商 LOGO（`ICONS` 表）一律内联——矢量用内联 `<svg>`，位图用 `data:image/…;base64` data URL；按钮、倒计时等界面图标同样内联 `<svg>`。面板不得加载任何外部资源：禁止 `<img src="https://…">`、CSS `url(http…)`、`@import`、`<link>` / `<script src>` 外链字体与图标库（导航用的 `<a href>` 不限）。`index.html` 本身经 `//go:embed` 编入动态库。
4. **注册元数据的展示字段**（`Name`、`Author`、`Logo`）不得包含 `& ' " < >`：会被宿主转义，并在面板上原样显示成实体。

### 回归测试

- `internal/logo/logo_test.go`：`logo.URL` 必须是内嵌 `logo.svg` 的 base64 data URL，能原样通过宿主转义，且素材满足正方形 / 不透明底板 / 自包含约束。
- `sdk_test.go` 的 `TestRegistrationLogoIsEmbedded`：注册载荷的 `Logo` 必须等于 `logo.URL`。
- `panel_test.go`：面板页面不得出现外链图片与外部资源，且每个供应商都有内联图标；内置违规样例，确保规则确实会触发。
- 改动图标、面板或注册元数据后运行 `CGO_ENABLED=1 go test ./...`。CI 的 test job 只跑 `go test ./internal/...`，根包的面板与注册测试仅在本地执行，提交前务必在本地跑全量测试。

### 已知代价（勿重复排查）

- **EasyCLIProxyAPI 的插件列表不显示内嵌图标**：其 `safePluginLogoUrl`（`src/services/pluginLogos.ts`）只放行绝对 `http(s)` 网址，明确拒绝 `data:`，内嵌图标在该客户端回落为通用拼图图标。CPAMC 不受影响（`PluginRow` 把 `logo` 原样交给 `<img src>`）。这是内嵌原则已知且已接受的代价，**不要为了迁就它改回外链**。本插件自带的「额度查询」面板由内核作为静态资源提供，其中的内联图标不经过 `metadata.Logo`，不受此限。

## 远端部署状态

> 部署状态**只记录在本节**，不要写进 `AGENTS.local.md`——那里只保存主机地址、账号、密钥等敏感信息，这些内容任何情况下都不得复制到本文件、README、提交或日志中。每次部署后更新本节并注明日期。

截至 2026-12-26：

- **部署方式**：docker-compose。compose 文件 `/root/cli-proxy-api/docker-compose.yaml`，容器名 `cli-proxy-api`，镜像 `eceasy/cli-proxy-api`（tag 由自动升级脚本推进，本文件不记录具体宿主版本，以 `docker inspect -f '{{.Config.Image}}' cli-proxy-api` 的实际输出为准）。
- **CPA 配置**：`/root/cli-proxy-api/etc/cli-proxy-api/config.yaml`（容器内挂载为 `/CLIProxyAPI/config.yaml`）。
- **插件目录**：`/root/cli-proxy-api/volumes/cli-proxy-api/plugins/linux/amd64`。
- **已部署插件**：`model-quota-cliproxyapi` v0.6.9（SDK 基线 v8.1.38），`.so` SHA-256 `c36f7e84a7d1295f31272693c1851a5d731eb617b5a5ac4fe38aced1aab04a30`（6,585,776 字节，2026-12-26 14:27:33 替换并重启）；同目录还有 `qoder-cliproxyapi` v0.1.0、`trae-cliproxyapi` v0.1.0。面板路径 `/v0/resource/plugins/model-quota-cliproxyapi/panel`。版本号随发版手工更新，线上跑的是哪份产物仍以哈希为准。
- **配置停用/开关**：2026-12-18 起远端 `plugins.configs.model-quota-cliproxyapi.deepseek_api_key` 已注释停用（不再查询 DeepSeek 额度，原值保留在注释行，恢复时取消注释并重启即可）。2026-12-26 起远端设置 `trae_show_ai_models: false`（Trae 额度卡片隐藏 `AI/` 开头的模型）。
- **注意**：插件目录出现 `*.bak-*` 时先确认来源——自动升级脚本留下的备份不属于本插件产物，验证完成前不要当作残留清理。
- **重启**：`docker restart cli-proxy-api`；要让 compose 环境变量变更生效，用 `cd /root/cli-proxy-api && docker-compose up -d`（docker-compose v5.5.1 可用）。
- **自动升级**：`/root/cli-proxy-api/scripts/cpa-auto-update.sh`（cron 每日 04:00；日志在 `scripts/logs/`，状态在 `scripts/state/state.json`）。ABI 守卫基线在同目录 `cpa-auto-update.env`（`EXPECTED_ABI=1`、`EXPECTED_SCHEMA=11`）；宿主版本由该脚本推进，以实际部署为准；最近一次审计（v8.1.38）确认该守卫仍无需调整。
- **密钥**：`CPA_PLUGIN_SECRET_KEY` 在 compose 的 `environment` 中注入，无需重复添加；`trae_console_password` 保存为 `enc:v1:` 密文，更换密码时用同一密钥重新加密（密钥见 `AGENTS.local.md`）：`printf '%s' '新密码' | CPA_PLUGIN_SECRET_KEY='<密钥>' go run ./cmd/secretbox encrypt`。
- **备份**：临时备份命名 `*.bak-<时间戳>`，验证通过后即删除；截至 2026-12-26 本插件的备份已全部清理。

### 发布流程

1. 在原仓库目录构建 `dist/model-quota-cliproxyapi.so`（zig，glibc 2.17，命令见上文），记下 SHA-256。哈希只在**同一目录、同一类检出**里重建才可复现，换目录或换检出都会得到不同哈希，不能据此判定产物被改动：同一提交换个目录构建，哈希就变（`-trimpath` 消不掉；2026-11-29 实测在临时 worktree 构建得到 `1ab57ff0…`，原目录构建为 `89e080d9…`）；面板页面 `resources/index.html` 也没有钉行尾，Windows autocrlf 检出是 CRLF、Linux 检出是 LF。
2. 上传到插件目录下的临时文件名 `model-quota-cliproxyapi.so.upload`，远端 `sha256sum` 必须与本地一致。
3. 等到静默窗口再切换，避免打断在途请求：`docker logs --since 10m` 近期没有代理请求，且容器网络命名空间里到 `:8317` 的已建立 TCP 连接为 0（`nsenter -t <容器 PID> -n ss -tn state established '( sport = :8317 )'`）。
4. `cp -p` 把原文件备份为 `*.bak-<时间戳>`，用 `chown --reference` / `chmod --reference` 同步属主与权限后 `mv -f` 原子替换。
5. `docker restart cli-proxy-api`，等 HTTP 就绪（实测从替换到就绪约 17 秒），然后逐项验证（见下）；验证失败就把备份 `mv` 回去并再次重启。就绪探测必须用容器 IP（`docker inspect` 查），该容器没有端口映射，宿主上的 `127.0.0.1:8317` 连不上——2026-12-12 的发布脚本曾因此误判。
6. 验证通过后删除备份与临时文件。

SSH 链路偶发超时：第 3–5 步应写成一个在服务器端以 `nohup setsid` 运行的脚本（内置失败自动回滚），本地只轮询它写出的结果文件，这样连接中断不会让发布停在半途。

### 验证要点

- 宿主只有在 `plugins.configs.<插件ID>.enabled: true` 时才会加载插件（`pluginhost/host.go`，缺省配置为 disabled），所以日志出现 `plugin loaded plugin_id=<ID>` 即证明「文件名 = configs 键」匹配成功；`.shadow/` 下的副本名为 `cliproxy-plugin-<插件ID>-<SHA-256 前 32 位>.so`，可用来确认线上实际加载的是哪份产物。
- 每次发布逐项确认：`docker logs` 里三个插件都出现 `plugin registered`；`docker exec cli-proxy-api sha256sum /CLIProxyAPI/plugins/linux/amd64/model-quota-cliproxyapi.so` 与产物一致；从宿主机经容器 IP 请求面板返回 HTTP 200。启动后的 `[warn]` 日志是宿主内置的非聊天模型目录提示（约 31 条），属正常现象。
- 管理查询路由需要 management secret-key；`config.yaml` 里的 `management.secret-key` 是 bcrypt 哈希（`$2a$`），**无法用于自动化调用管理路由**。端到端查询只能由持有明文密钥的人在浏览器里验证，或从 `gin_logger` 日志里看 `GET /v0/management/plugins/model-quota-cliproxyapi/query` 的状态码与耗时。不要用猜测或错误的密钥、也不要用无密钥请求试探：会触发宿主对来源 IP 的临时封禁，而且无密钥请求对已存在或不存在的路径都返回 401，探测得不到任何信息。
- 容器网络为 `public-gateway`（无端口映射），端口 8317；从宿主机直连容器 IP（用 `docker inspect` 查）可访问无需鉴权的资源路由。`gin_logger` 日志里的来源 IP：经 caddy 的请求来自外部用户，网关地址（如 `172.20.0.1`）是宿主机自己发起的请求。

### 发布记录：内嵌图标（2026-11-29 22:50）

- **变更**：线上 `.so` 由 `b8df990b2f5be1bd8e11f1b874b4924e729534e5d63cdcf2eb869422b799da2e`（外链图标构建，6,570,088 字节）更新为 `89e080d944241eaef4120183f244818c4da9cb61a86304135a7acb01f91eafa7`（内嵌图标构建，6,572,920 字节），版本号仍为 0.6.0。
- **源码**：由提交 `7230b97` 构建；同日在原仓库目录从该提交重建，哈希与线上一致。
- **预检**：最近 10 分钟只有管理面板请求，到 `:8317` 的已建立连接为 0。
- **过程**：按「发布流程」执行；22:50:32 替换，22:50:49 HTTP 就绪，不可用约 17 秒。
- **验证**：三个插件均出现 `plugin registered`（本插件 `version=0.6.0`）；容器内哈希与产物一致；`.shadow/cliproxy-plugin-model-quota-cliproxyapi-89e080d944241eaef4120183f244818c.so`；面板 HTTP 200；启动告警与上一次启动类型相同，本插件无告警。管理接口的 `logo` 字段需要明文管理密钥，没有在远端直接读取；同一份产物已在本地 CPA v8.1.8 上验证。
- **收尾**：临时备份与 `/tmp` 下的发布脚本已删除。
- **回滚**：在原仓库目录从提交 `400f748` 重建上一版，按「发布流程」替换并重启，以重建后的实际哈希为准；只回退插件列表图标。`7230b97` 推送后仓库根目录不再有 `logo.svg`，上一版引用的外链图标会 404，回滚后插件列表回落为通用图标。

### 发布记录：OpenCode 退订信息态（2026-12-05 13:56）

- **变更**：线上 `.so` 由 `89e080d944241eaef4120183f244818c4da9cb61a86304135a7acb01f91eafa7`（v0.6.0，6,572,920 字节）更新为 `15dfdbf4cc388417eb036ff416a6b67b7d45d38e6df62fd0ae91396e7e71058e`（v0.6.1，6,576,696 字节）。
- **内容**：OpenCode Go 退订（403 + `EntitlementError`）与订阅到期后的空记录改为灰色「未订阅」信息条目，不再写入 `report.Errors`；面板空状态不再显示「正在获取数据...」；SDK 基线升至 CPA `v8.1.15`（`pluginabi` 与 v8.1.8 逐字节一致）。
- **源码**：由提交 `24bbc4e` 构建，同日在原仓库目录从该提交重建，哈希与线上一致。
- **预检**：**按用户明确要求跳过静默窗口检查**（此前脚本因客户端空闲 keep-alive 长连接导致 `:8317` 已建立连接数长期为 1、静默窗口始终不成立而卡住）。这是对本节流程第 3 步的一次性豁免，后续发布仍应先尝试取得静默窗口。
- **过程**：13:56:13 备份并原子替换，13:56:26 HTTP 就绪，不可用约 13 秒。
- **验证**：三个插件均出现 `plugin registered`（本插件 `version=0.6.1`）；容器内哈希与产物一致；`.shadow/cliproxy-plugin-model-quota-cliproxyapi-15dfdbf4cc388417eb036ff416a6b67b.so`；面板 HTTP 200（34,674 字节，含「暂无可展示的额度数据」与 `quota-row.notice` / `status-badge muted` 新样式）；重启后无本插件相关 `[warn]`/`[error]`。
- **收尾**：临时备份、服务器端发布脚本、本机临时脚本均已删除；服务器上没有 `*.bak-*` 残留。
- **回滚**：从提交 `24bbc4e` 的父提交 `4859b32` 构建 v0.6.0，按「发布流程」替换并重启；或直接用 `git revert 24bbc4e`。

### 发布记录：SDK 基线升至 v8.1.18（2026-12-08 16:22）

- **变更**：线上 `.so` 由 `15dfdbf4cc388417eb036ff416a6b67b7d45d38e6df62fd0ae91396e7e71058e`（v0.6.1，SDK v8.1.15）更新为 `1634552fe6453b1e47c48cc2005ba311c3634611efadabed5caaaeb1e458f770`（v0.6.2，SDK v8.1.18）。产物字节数与 v0.6.1 相同（6,576,696），哈希因基线不同而不同。
- **内容**：**零代码改动**，仅 SDK 依赖与版本号。v8.1.18 的 `SchemaVersion=12` 新增能力全为可选 compaction（本插件不声明），`ABIVersion=1`、`SchemaVersionRawManagementResponse=6`、管理面源码逐字节未变。
- **源码**：由提交 `7b67468` 构建，同日在原仓库目录从该提交重建，哈希与线上一致。
- **预检**：**按用户明确要求跳过静默窗口检查**，直接替换重启（同 2026-12-05 的一次性豁免）。
- **前置发现**：部署前宿主已由自动升级脚本推进，插件基线升级与宿主对齐。
- **过程**：16:22:29 备份并原子替换，16:22:42 HTTP 就绪，不可用约 13 秒。
- **验证**：三个插件均 `plugin registered`（本插件 `version=0.6.2`；同目录 opencode 已升到 v1.0.3、trae v0.1.0）；容器内哈希与产物一致；`.shadow/cliproxy-plugin-model-quota-cliproxyapi-1634552fe6453b1e47c48cc2005ba311.so`；面板 HTTP 200（34,674 字节，退订信息态样式仍在）；重启后无本插件相关 `[warn]`/`[error]`。
- **收尾**：本次 `*.bak-20261208-162229` 已删除，服务器端发布脚本 `/root/deploy-062.sh` 已删除。目录中 `opencode-cliproxyapi.so.bak-1.0.2` 属自动升级脚本，未动。
- **回滚**：在提交 `7b67468` 的父提交上构建 v0.6.1（SDK v8.1.15），或在原目录 `go get github.com/router-for-me/CLIProxyAPI/v8@v8.1.15` 后重建；回滚插件基线不影响宿主运行（宿主版本以实际部署为准）。

### 发布记录：SDK 基线升至 v8.1.22（2026-12-12 10:05）

- **变更**：线上 `.so` 由 `1634552fe6453b1e47c48cc2005ba311c3634611efadabed5caaaeb1e458f770`（v0.6.2，SDK v8.1.18）更新为 `a43cbc038d881b488e696df84ab20ada5d5e839ae2441fff4346d40184d21115`（v0.6.3，SDK v8.1.22）。产物字节数仍为 6,576,696，哈希因基线不同而不同。
- **内容**：**零代码改动**，仅 SDK 依赖与版本号。v8.1.22 的 `SchemaVersion=13` 新增能力全部可选（response/stream 拦截器省略请求体），本插件不声明；`ABIVersion=1`、`SchemaVersionRawManagementResponse=6`，管理面源码逐字节未变。详见上文 2026-12-12 审计结论。
- **源码**：由提交 `35a2d8d` 构建。
- **预检**：**按用户明确要求跳过静默窗口检查**，直接替换重启（同 2026-12-05、2026-12-08 的一次性豁免）。
- **过程**：10:05:54 备份并原子替换后重启。部署脚本把就绪探测写成宿主 `127.0.0.1:8317`（该容器无端口映射），探测必然失败；脚本被终止后改用容器 IP 手动完成验证，未触发回滚。
- **验证**：三个插件均 `plugin registered`（本插件 `version=0.6.3`）；宿主与容器内哈希均为 `a43cbc03…`；`.shadow/cliproxy-plugin-model-quota-cliproxyapi-a43cbc038d881b488e696df84ab20ada.so`；面板 HTTP 200（34,674 字节）。
- **收尾**：`*.bak-20261212100554`、服务器端发布脚本与 `/tmp` 临时文件均已删除，插件目录无残留。
- **回滚**：在提交 `35a2d8d` 的父提交 `6b9b92c` 上构建 v0.6.2（SDK v8.1.18）替换重启；回滚插件基线不影响宿主运行。

### 发布记录：登录单飞与查询单飞 v0.6.4（2026-12-13 12:38）

- **变更**：线上 `.so` 由 `a43cbc038d881b488e696df84ab20ada5d5e839ae2441fff4346d40184d21115`（v0.6.3）更新为 `94d0005c4218a04b329554057915ec158289904d946fdd6496b589a03193ef70`（v0.6.4，6,581,056 字节）。
- **内容**：Trae 控制台登录键级单飞（`balance/trae.go` 的 `ensureTraeCookie` + `traeLoginGates`，缓存缺失时并发查询串行化登录并共享结果，对齐 trae-cliproxyapi `ensureConsoleCookie`）；管理查询路由在途单飞（`main.go` 的 `querySingleFlight`，并发 `/query` 请求共享同一次在途结果，串行请求仍实时查询）；Trae 测试支持 `-count>1` 重复运行（重置包级 Cookie 缓存）。
- **源码**：由提交 `2374e40` 构建。
- **预检**：静默窗口成立——近 10 分钟仅管理面板请求（gin_logger 无代理流量），容器网络命名空间内 `:8317` 已建立连接为 0。
- **上传**：pscp 对该链路持续连接超时（plink 同期正常），改用 plink stdin 流式传输：本地 gzip+base64（3,487,440 字符文本）→ 远端 `base64 -d | gunzip` 落盘为 `.so.upload`，远端 sha256sum 与本地一致（解码时行尾 `\r` 会触发一条无害的 "invalid input" 告警，产物完整）。
- **过程**：服务器端 `nohup setsid` 脚本（哈希校验 → 备份 → 权限同步 → 原子替换 → 重启 → 容器 IP 就绪探测 → 注册/版本/容器哈希校验，任一步失败自动回滚）。12:38:11 替换，12:38:12 重启，12:38:22 就绪（约 10 秒），全程零人工干预。
- **验证**：三个插件均 `plugin registered`（本插件 `version=0.6.4`）；宿主与容器内哈希均为 `94d0005c…`；`.shadow/cliproxy-plugin-model-quota-cliproxyapi-94d0005c4218a04b329554057915ec15.so`；面板 HTTP 200（34,674 字节）；重启后无本插件相关 `[warn]`/`[error]`。
- **收尾**：`*.bak-20261213123811`、`/tmp/mq-*` 上传/脚本/结果文件均已删除，插件目录无残留（同目录 `opencode-cliproxyapi.so`、`trae-cliproxyapi.so` 未动）。
- **回滚**：在提交 `2374e40` 的父提交 `87f725f` 上构建 v0.6.3（代码与 `35a2d8d` 一致，仅文档差异），按「发布流程」替换重启。

### 发布记录：OpenCode Go/Zen 合并卡片 v0.6.5（2026-12-18 15:11）

- **变更**：线上 `.so` 由 `94d0005c4218a04b329554057915ec158289904d946fdd6496b589a03193ef70`（v0.6.4，SDK v8.1.22）更新为 `00213ba287bc591e865f5ed2f6e9e13e75f75165705d8b674421305aa68bff74`（v0.6.5，SDK v8.1.31，6,582,816 字节）。
- **内容**：OpenCode Go/Zen 合并为一张标题为 `opencode` 的卡片，卡内分「Go 套餐」「Zen 余额」两段展示，共用一个 `opencode_api_key`；SDK 基线此前已升至 v8.1.31。
- **源码**：由提交 `9d7fd00` 构建（版本号 0.6.5）。
- **远端配置**：部署同时将 `/root/cli-proxy-api/etc/cli-proxy-api/config.yaml` 中 `plugins.configs.model-quota-cliproxyapi.deepseek_api_key` 注释停用（YAML 中无生效的 `deepseek_api_key`，原值保留在注释行），重启后确认仍处于停用状态。
- **过程**：首次部署脚本因版本号提取正则未覆盖 `plugin_name` 字段导致误判并自动回滚（新产物哈希/面板实际正常）；修正校验后重新部署，15:11:03 备份并原子替换重启，15:11:04 插件完成注册。
- **验证**：三个插件均 `plugin registered`（本插件 `version=0.6.5`，同目录 opencode v1.0.4、trae v0.1.0）；容器内哈希与产物一致；`.shadow/cliproxy-plugin-model-quota-cliproxyapi-00213ba287bc591e865f5ed2f6e9e13e.so`；面板 HTTP 200（36,363 字节）；`deepseek_api_key` 生效行数为 0。
- **收尾**：`*.bak-20261218151103`、服务器端部署脚本与 `/tmp` 临时文件均已删除，插件目录无残留。
- **回滚**：在提交 `2374e40` 上构建 v0.6.4（SDK v8.1.22）替换重启；远端 DeepSeek 配置停用需要保留时无需恢复。

### 发布记录：OpenCode 卡片细节与 Trae 明细 v0.6.6（2026-12-18 15:38）

- **变更**：线上 `.so` 由 `00213ba287bc591e865f5ed2f6e9e13e75f75165705d8b674421305aa68bff74`（v0.6.5，6,582,816 字节）更新为 `1a36be986a8326669adb4e8c9d7a52174e5435ce5142e177c966f6c19adde514`（v0.6.6，6,584,032 字节）。
- **内容**：OpenCode 合并卡片标题改为 `OpenCode`，收紧间距并取消网格拉伸（卡片显示高度由 539px 降至 454px）；Trae 卡片的 token 已用量/总量明细并入「重置于」同一行。
- **源码**：由提交 `28d8356` 构建。
- **远端配置**：`deepseek_api_key` 保持注释停用（重启后确认生效行数为 0）。
- **过程**：15:38:25 备份并原子替换重启；15:38:27 插件注册 v0.6.6。
- **验证**：三个插件均 `plugin registered`（本插件 `version=0.6.6`，同目录 opencode v1.0.4、trae v0.1.0）；容器内哈希与产物一致；`.shadow/cliproxy-plugin-model-quota-cliproxyapi-1a36be986a8326669adb4e8c9d7a5217.so`；面板 HTTP 200（37,617 字节）；`deepseek_api_key` 生效行数为 0。
- **收尾**：`*.bak-20261218153825`、服务器端部署脚本与 `/tmp` 临时文件均已删除，插件目录无残留。
- **回滚**：在提交 `67e1a86` 上构建 v0.6.5（SHA-256 `00213ba2…`）替换重启。

### 发布记录：Trae 明细缩短 v0.6.7（2026-12-18 15:49）

- **变更**：线上 `.so` 由 `1a36be986a8326669adb4e8c9d7a52174e5435ce5142e177c966f6c19adde514`（v0.6.6，6,584,032 字节）更新为 `9263cb76ff50f445c900b2e82cd4f562bb3589e4be9ae95036442e9c7185e112`（v0.6.7，6,584,352 字节）。
- **内容**：Trae 卡片仅显示缩短后的 token 用量（如「已用 0 / 5.00亿」），面板渲染时去掉 ` tokens（xx%）` 后缀，接口返回的完整明细不变。
- **源码**：由提交 `e0edd79` 构建。
- **远端配置**：`deepseek_api_key` 保持注释停用（重启后确认生效行数为 0）。
- **过程**：15:49:26 备份并原子替换重启；15:49:28 插件注册 v0.6.7。
- **验证**：三个插件均 `plugin registered`（本插件 `version=0.6.7`，同目录 opencode v1.0.4、trae v0.1.0）；容器内哈希与产物一致；`.shadow/cliproxy-plugin-model-quota-cliproxyapi-9263cb76ff50f445c900b2e82cd4f562.so`；面板 HTTP 200（37,899 字节）；`deepseek_api_key` 生效行数为 0。
- **收尾**：`*.bak-20261218154926`、服务器端部署脚本与 `/tmp` 临时文件均已删除，插件目录无残留。
- **回滚**：在提交 `773620e` 上构建 v0.6.6（SHA-256 `1a36be98…`）替换重启。

### 发布记录：Trae AI/ 模型开关 v0.6.9（2026-12-26 14:27）

- **变更**：线上 `.so` 由 `9263cb76ff50f445c900b2e82cd4f562bb3589e4be9ae95036442e9c7185e112`（v0.6.7，SDK v8.1.31，6,584,352 字节）更新为 `c36f7e84a7d1295f31272693c1851a5d731eb617b5a5ac4fe38aced1aab04a30`（v0.6.9，SDK v8.1.38，6,585,776 字节）。
- **内容**：新增 `trae_show_ai_models` 布尔配置（默认 `true`）：设为 `false` 时 Trae 额度卡片隐藏 `config_name` 以 `AI/` 开头的在役模型；同时带上 SDK 基线由 v8.1.31 升至 v8.1.38（无代码改造需求，详见审计结论）。
- **源码**：由提交 `ada5f8b` 构建。
- **远端配置**：`/root/cli-proxy-api/etc/cli-proxy-api/config.yaml` 的 `plugins.configs.model-quota-cliproxyapi` 下新增 `trae_show_ai_models: false`；`deepseek_api_key` 保持注释停用。
- **预检**：静默窗口**未成立**——近 10 分钟有持续的 `POST /v1/messages?beta=true` 代理流量（来源 `172.20.0.4`），容器网络命名空间内 `:8317` 已建立连接 3 条；按用户明确部署指令继续执行，由服务器端脚本内置失败回滚兜底。
- **上传**：pscp 连接超时（与 2026-12-13 相同），改用 plink stdin 流式传输（本地 gzip+base64 → 远端 `base64 -d | gunzip` 落盘 `.so.upload`），远端 sha256sum 与本地一致。
- **过程**：服务器端 `nohup setsid` 脚本（哈希校验 → 备份插件与配置 → 写入 `trae_show_ai_models: false` → 权限同步原子替换 → 重启 → 容器 IP 就绪探测 → 注册/版本/容器哈希校验，任一步失败自动回滚插件与配置）。14:27:33 替换并重启，14:27:35–39 三个插件依次完成注册，面板就绪。
- **验证**：三个插件均 `plugin registered`（本插件 `version=0.6.9`，同目录 qoder v0.1.0、trae v0.1.0）；容器内哈希与产物一致；`.shadow/cliproxy-plugin-model-quota-cliproxyapi-c36f7e84a7d1295f31272693c1851a5d.so`；面板 HTTP 200（37,899 字节）；`deepseek_api_key` 生效行数为 0；配置中 `trae_show_ai_models: false` 已生效；重启后无本插件相关 `[warn]`/`[error]`；配置属主权限保持 `root:root 600`。
- **收尾**：`*.bak-20261226-142733`（插件与配置备份）、服务器端部署脚本与 `/tmp/mq-*` 临时文件均已删除，插件目录无残留。
- **回滚**：在提交 `a20465b` 上构建 v0.6.8 替换重启（如需回到线上原 v0.6.7 则用提交 `e0edd79`），并删除远端配置中的 `trae_show_ai_models: false` 行后重启。
