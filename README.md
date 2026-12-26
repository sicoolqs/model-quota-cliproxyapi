# Model Quota (大模型额度与余额查询)

<p align="center">
  <a href="#english">English</a> | <a href="#中文">简体中文</a>
</p>

---

<span id="中文"></span>

## 中文说明

**Model Quota (`model-quota-cliproxyapi`)** 是专为 [CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI) 及 [EasyCLIProxyAPI](https://github.com/router-for-me/EasyCLIProxyAPI) 开发的原生动态库插件。

它在桌面端或网页端提供一个优雅聚合的监控面板，帮助开发者实时掌握各个大模型供应商的账户余额、Coding Plan 套餐用量、5 小时/每周额度进度条与重置倒计时。

### ✨ 特性

- 📊 **同供应商深度聚合**：智谱 GLM 的 5 小时额度、每周额度、月度 MCP 调用次数全部整合于同一张卡片，清晰直观。
- ⏳ **精确重置倒计时**：清晰显示下次额度重置的具体日期时间以及相对倒计时（如 `重置于 10/18 23:30 (2小时45分后)`）。
- 🎨 **官方矢量 LOGO 与原生适配**：内联智谱 GLM 彩色几何渐变 LOGO 与 DeepSeek 蓝鲸 LOGO，完全适配 EasyCLIProxyAPI 的浅色与深色主题；插件列表图标同样内嵌于动态库（data URL），不依赖 GitHub 等外部图床。
- 🏢 **Trae 企业模型额度**：邮箱/密码自动登录控制台并缓存会话，只展示在役企业模型的周期限额、已用比例、重置倒计时与成员用量；可通过 `trae_show_ai_models` 开关控制是否显示 `AI/` 开头的模型（默认显示）。
- 🔐 **配置密文支持**：`trae_console_password` 支持 `enc:v1:` AES-256-GCM 密文，密钥由环境变量 `CPA_PLUGIN_SECRET_KEY` 注入，配置文件中不落明文。
- 🔑 **标准插件配置支持**：API Key 通过官方生命周期配置钩子（`plugins.configs.model-quota-cliproxyapi`）安全传入，可在客户端界面配置，也可在配置文件中按需指定。
- 🛡️ **严格遵循 CPA 路由安全规范**：静态界面挂载于资源路由，动态额度查询通过受管理密钥鉴权的管理路由执行，安全可靠。
- ⚡ **零额外依赖**：纯静态资源全嵌入，原生 C ABI 交互，通过内核宿主回调（`host.http.do`）发起网络查询，完美复用本地代理设置。

### 📦 支持的供应商与指标

| 供应商 | 查询指标 | 数据来源 |
|---|---|---|
| **智谱 GLM** | 5 小时额度比例、每周额度比例、MCP 每月调用、套餐档位 (Lite/Pro 等)、下次重置时间 | `https://open.bigmodel.cn/api/monitor/usage/quota/limit` |
| **DeepSeek** | 账户总余额、币种、可用状态 | `https://api.deepseek.com/user/balance` |
| **OpenCode Go** | 滚动 (5 小时)/每周/每月额度比例与重置时间；未订阅时显示「未订阅」信息态（不报错） | `https://opencode.ai/zen/go/v1/usage` |
| **OpenCode Zen** | 账户可用余额（MicroCents 换算美元）、计费模式与信用额度 | `https://opencode.ai/console/api/billing/status` |
| **Trae Enterprise** | 企业模型当前周期额度（已用/限额 tokens、百分比与重置时间） | `https://console.enterprise.trae.cn`（控制台接口，邮箱/密码自动登录） |
| *更多供应商* | *架构高度模块化，持续拓展中* | *统一接口抽象* |

> Trae Enterprise 仅展示在役企业模型：控制台对停用/历史轮换模型返回 1 个单位（10,000 tokens）的占位额度，插件会自动过滤；模型名使用 `config_name`，与 trae-cliproxyapi 已发布清单一致。`trae_show_ai_models` 设为 `false` 时隐藏名称以 `AI/` 开头的模型（默认 `true`）。
>
> OpenCode 的 `opencode_api_key` 同时查询 Go 套餐用量与 Zen 账户余额。退订 Go 后 `/zen/go/v1/usage` 会返回 `403 + EntitlementError`，这是正常的订阅状态而非查询故障：插件把它渲染为灰色的「未订阅」信息条目，Zen 余额照常显示；只有真正的网络/鉴权故障才会出现在错误区。

### 🚀 安装与使用

#### 方式一：通过 EasyCLIProxyAPI 插件商店安装（推荐）

1. 在客户端打开 **「插件」->「插件商店」**。
2. 搜索 **`model-quota-cliproxyapi`** 或 **`大模型额度`**，点击安装。
3. 安装完成后重启内核，侧边栏或插件列表中将直接出现 **「额度查询」** 按钮。

#### 方式二：手动离线安装

1. 从 [Releases](https://github.com/sicoolqs/model-quota-cliproxyapi/releases) 下载适合您操作系统的 ZIP 压缩包（如 `model-quota-cliproxyapi_0.6.9_windows_amd64.zip`）。
2. 解压并将动态库（Windows 为 `model-quota-cliproxyapi.dll`，Linux 为 `model-quota-cliproxyapi.so`，macOS 为 `model-quota-cliproxyapi.dylib`）放入内核的 `plugins/<GOOS>/<GOARCH>/` 或 `plugins/` 目录。

   **实际部署目录示例**（按您的运行环境任选其一）：

   ```text
   # Linux 服务器 / Docker（amd64，如 CPA 官方镜像默认路径）
   /CLIProxyAPI/
   └── plugins/
       └── linux/
           └── amd64/
               └── model-quota-cliproxyapi.so        # Linux x64

   # Linux ARM64（如树莓派、ARM 云主机）
   /CLIProxyAPI/
   └── plugins/
       └── linux/
           └── arm64/
               └── model-quota-cliproxyapi.so

   # Windows（本机直接运行）
   CLIProxyAPI\
   └── plugins\
       └── windows\
           └── amd64\
               └── model-quota-cliproxyapi.dll       # Windows x64

   # macOS Apple Silicon
   /Applications/CLIProxyAPI/
   └── plugins/
       └── darwin/
           └── arm64/
               └── model-quota-cliproxyapi.dylib

   # 扁平目录（不按平台分层，内核同样可发现）
   /CLIProxyAPI/
   └── plugins/
       └── model-quota-cliproxyapi.so
   ```

   > 💡 注意：目录名使用 Go 的平台标识——`linux` / `windows` / `darwin`（macOS），而非 `macos`；Linux 产物请选择与您容器/系统 libc 匹配的版本（glibc 或 musl）。
3. 在 `config.yaml` 中配置启用：
   ```yaml
   plugins:
     enabled: true
     dir: "plugins"
     configs:
       model-quota-cliproxyapi:
         enabled: true
         priority: 1
         glm_api_key: "你的智谱API密钥"
         deepseek_api_key: "你的DeepSeek密钥"
         opencode_api_key: "你的OpenCode Zen密钥"   # 同时用于 Go 套餐用量与 Zen 账户余额
         # Trae 企业版：插件用邮箱/密码自动登录控制台并缓存会话 Cookie，失效时自动重登
         trae_console_email: "you@example.com"
         trae_console_password: "你的控制台密码"   # 支持 enc:v1: 密文
         # trae_base_url: "https://console.enterprise.trae.cn"   # 默认值，可省略
         # trae_show_ai_models: true   # 是否显示 "AI/" 开头的模型，设为 false 隐藏
   ```

   `trae_console_password` 支持 `enc:v1:` 密文（AES-256-GCM），密钥由环境变量 `CPA_PLUGIN_SECRET_KEY` 注入。生成密文：

   ```bash
   export CPA_PLUGIN_SECRET_KEY='一段足够长的随机密钥'
   printf '%s' '你的控制台密码' | go run ./cmd/secretbox encrypt
   # 输出 enc:v1:...，替换 YAML 中的明文密码
   ```

   部署时需要把同一密钥注入 CPA 进程环境（如 `docker-compose.yml` 的 `environment`）；密钥缺失或错误时，Trae 查询会明确报解密失败。

---

<span id="english"></span>

## English

**Model Quota (`model-quota-cliproxyapi`)** is an official-compliant native dynamic library plugin for [CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI) and [EasyCLIProxyAPI](https://github.com/router-for-me/EasyCLIProxyAPI).

It provides an intuitive, consolidated dashboard to monitor your AI provider accounts, including GLM Coding Plan quotas, 5-hour/weekly usage progress, reset countdowns, DeepSeek balances, OpenCode Go plan usage, OpenCode Zen account balance, and Trae Enterprise model quotas.

### ✨ Features

- 📊 **Consolidated Provider View**: All limits for the same provider (e.g. GLM 5-hour limit, weekly limit, MCP calls) are grouped into a single card.
- ⏳ **Reset Time Countdowns**: Live countdowns indicating when your quota window will replenish (e.g. `Resets at 23:30 (in 2h 45m)`).
- 🎨 **Official Vector Logos & Dark Mode**: Inline SVG graphics for GLM and DeepSeek, automatically adapting to light and dark themes. The plugin-list icon is embedded in the library as a data URL and never depends on an externally hosted file.
- 🏢 **Trae Enterprise Quotas**: Automatic console login with email/password and cached sessions; only active enterprise models are shown, with usage progress, reset countdowns and member usage. Set `trae_show_ai_models: false` to hide models whose name starts with `AI/`.
- 🔐 **Encrypted Secrets**: `trae_console_password` supports `enc:v1:` AES-256-GCM ciphertext keyed by `CPA_PLUGIN_SECRET_KEY`, so plugin config never stores the plaintext.
- 🔑 **Standard Plugin Configuration**: Upstream API keys are configured securely via standard plugin configurations (`plugins.configs.model-quota-cliproxyapi`).
- 🛡️ **CPA Architecture Compliant**: Strictly adheres to CPA route boundary specifications. Dynamic queries are secured under `/v0/management/...`, and UI assets are cleanly served as static resources.
- ⚡ **Zero External Dependencies**: Embedded UI resources, native C ABI invocation, and requests issued securely through host callbacks (`host.http.do`).

### 📄 License

MIT License © 2026 ZRZ-0805
