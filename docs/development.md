# 开发与测试

[返回 README](../README.md) · [部署与配置](deployment.md)

## 环境

- Go 1.25 或更新版本。
- Node.js：22.x 的 22.12+、24.x 或 26+，具体约束见 [`web/package.json`](../web/package.json)。
- pnpm 10+、Git；Windows 使用 PowerShell 5.1+，Unix 环境或 Git Bash 使用 Bash。
- 可选：执行 Go race 检查需要本机 C 编译器；浏览器 E2E 需要 Python、Playwright 和本机 Edge / Chrome。

依赖版本由 `go.mod`、`go.sum` 和 `pnpm-lock.yaml` 固定。使用 `pnpm install --frozen-lockfile` 和只读 Go 模式验证，不用全量更新依赖替代安装。

## 日常开发与预览

在仓库根目录执行：

```sh
pnpm install      # 安装前端依赖
pnpm dev          # 启动 Go 后端 + Vite 前端热更新（自动代理 /api、/healthz、/bootstrap）
pnpm build        # 构建前端（保留 web/dist/.keep 并校验产物）并编译当前平台二进制
pnpm preview      # 启动当前平台二进制预览生产态（未构建时自动构建）
pnpm typecheck    # 前端 TypeScript 类型检查
pnpm test         # 运行前端测试与 Go 测试
```

也可以按需单独运行：`pnpm dev:web`、`pnpm dev:server`、`pnpm build:web`、`pnpm build:server`、`pnpm preview:web`。

## 项目结构

| 路径                  | 职责                                                               |
| --------------------- | ------------------------------------------------------------------ |
| `cmd/sourcebucket`    | 启动入口、组件接线与服务生命周期                                   |
| `internal/config`     | 启动配置、密钥持久化与运行时设置                                   |
| `internal/database`   | SQLite、迁移和数据访问                                             |
| `internal/security`   | 初始化、登录、Token、签名链接和加密凭据                            |
| `internal/server`     | HTTP API、权限边界与文件发布流程                                   |
| `internal/storage`    | 本地磁盘与 GitHub 存储后端                                         |
| `internal/minecraft`  | 有界 ZIP / JAR 元数据解析与文件哈希                                |
| `internal/cloudflare` | 可信代理 IP / 协议、可选可信入口与 Access JWT 校验；不管理隧道进程 |
| `web/src`             | React 管理台                                                       |
| `web/embed.go`        | 编译产物嵌入与 SPA 静态资源处理                                    |
| `scripts`             | 正式构建、资源检查与真实单文件 E2E                                 |

## 正式构建

Windows：

```powershell
powershell -NoProfile -File .\scripts\build.ps1 -TargetOS windows -TargetArch amd64
powershell -NoProfile -File .\scripts\build.ps1 -TargetOS linux -TargetArch amd64
```

Bash：

```sh
bash scripts/build.sh
bash scripts/build.sh linux amd64
```

不传目标时使用当前 Go 目标环境或宿主平台。脚本从自身位置定位仓库，可在其他工作目录调用；执行顺序如下，任一步失败都会停止：

1. `pnpm install --frozen-lockfile` 安装锁定依赖。
2. `pnpm --dir web run build` 执行 TypeScript 检查并生成 Vite 生产资源。
3. 校验 `web/dist`，拒绝源文件、秘密路径、source map 等非发布文件。
4. 执行前端测试。
5. `CGO_ENABLED=0` 下校验 Go 依赖并在宿主平台执行 Go 测试。
6. 按目标 OS / 架构构建 Go 可执行文件。

输出为 `bin/ni-sourcebucket-<GOOS>-<GOARCH>[.exe]`。SQLite 使用纯 Go 驱动；构建后的程序内嵌管理台，不需要 Node.js、外置前端服务、sqlite3 命令或 C 运行时工具链。远端存储与隧道仍需网络和外部服务。

交叉编译时测试在宿主平台执行，不会自动运行目标二进制。发布新平台前还应在对应系统验证实际运行。

### 前端资源占位

Git 只跟踪 `web/dist/.keep`，不跟踪 `node_modules` 和生产资源。它允许尚未构建前端的源码检出执行 Go 测试，但直接用这个状态生成的程序会返回 **503：前端未构建**。

Vite 构建会清空 dist；正式构建脚本无论成功或失败都保留 `.keep`。更新前端后必须重新构建 Go 二进制，不能只复制 JS / CSS。不要在 dist 中放置运行数据或凭据。

## 单独运行检查

前端：

```sh
pnpm install --frozen-lockfile
pnpm typecheck
pnpm test:web
```

Go / PowerShell（从仓库根目录运行，缓存仅写入忽略的 `.snow/`）：

```powershell
$cache = Join-Path (Get-Location).Path '.snow/build-cache'
$env:GOCACHE = Join-Path $cache 'go'
$env:GOTMPDIR = Join-Path $cache 'tmp'
New-Item -ItemType Directory -Force -Path $env:GOCACHE, $env:GOTMPDIR | Out-Null
$env:CGO_ENABLED='0'
go mod verify
go test -mod=readonly -count=1 ./...
go vet -mod=readonly ./...
```

Go / Bash：

```sh
export GOCACHE="$PWD/.snow/build-cache/go"
export GOTMPDIR="$PWD/.snow/build-cache/tmp"
mkdir -p "$GOCACHE" "$GOTMPDIR"
CGO_ENABLED=0 go mod verify
CGO_ENABLED=0 go test -mod=readonly -count=1 ./...
CGO_ENABLED=0 go vet -mod=readonly ./...
```

这些只设置当前进程环境，不使用 `go env -w` 修改全局配置。新增依赖确需 `go mod tidy` 时，在包含最终全部 import 的整合代码上执行，审阅 `go.mod` / `go.sum`，再用 `-mod=readonly` 重跑验证；不要提交缓存或临时 modfile。

可选竞态检测需要 C 编译器，但不改变正式产物的纯 Go 构建方式：

```powershell
$env:CGO_ENABLED='1'
go test -mod=readonly -race -count=1 ./...
$env:CGO_ENABLED='0'
```

```sh
CGO_ENABLED=1 go test -mod=readonly -race -count=1 ./...
```

## 真实单文件 E2E

先使用正式脚本生成宿主平台的二进制。安装 Python Playwright，并确保已有本机 Edge（默认 `msedge` channel）或 Chrome：

```sh
python -m pip install playwright
python scripts/smoke/e2e.py --help
```

Windows 示例：

```powershell
python scripts/smoke/e2e.py --exe bin/ni-sourcebucket-windows-amd64.exe --runtime-root .snow/smoke-runtime --artifacts .snow/smoke-artifacts
```

Linux amd64 上已安装 Chrome 时的调用方式：

```sh
python scripts/smoke/e2e.py --exe bin/ni-sourcebucket-linux-amd64 --browser-channel chrome --runtime-root .snow/smoke-runtime
```

脚本启动**真实 Go 可执行文件**，使用内嵌前端、SQLite 和本地存储，不依赖前端开发服务器或模拟业务 API。它在指定临时根目录下创建随机运行目录、loopback 端口和凭据，覆盖：

- 初始化、登录、Cookie 与 CSRF。
- 项目创建、仅写权限更新与不同项目作用域。
- Fabric JAR 上传、发布、幂等确认、哈希与下载。
- Token 有效期、IP、限流、撤销与元数据脱敏。
- 限次链接、显式撤销和创建者退出后的失效。
- 配置保存、凭据保留、密钥持久化与重启恢复。
- SPA / API / 静态资源边界及登录限流。
- Edge / Chrome 桌面和移动尺寸下的真实界面操作。

脚本在结束或断言失败后精确停止所启动的服务并清理随机配置、密钥和数据；不要把临时目录设为生产数据目录。可选截图输出不包含凭据，也不应提交到 Git。

GitHub 相关 Go 测试使用受控 HTTP 服务，不需要真实凭据；代理边界测试验证可信 peer、转发 IP、协议解析与可选 Access JWT 策略。它们不代表真实 GitHub 上传或外部 HTTPS / 隧道 / Access 部署已完成联通验证。应用只移除了 Cloudflared 进程与隧道管理界面，服务端仍保留可选的可信入口和 Access JWT 校验，配置与外部网络边界见部署文档。

### 独立整合验收脚本

`scripts/smoke/integration_acceptance.py` 复用既有 E2E 的私有运行目录和 HTTP 客户端，针对真实宿主二进制检查游戏版本字段、默认值与汇总、发布元数据编辑、版本号或文件名的并发冲突、原存储不变、图片验证、代理默认边界、MCP 协议与每请求鉴权，以及管理员应急恢复。

```powershell
python -B scripts/smoke/integration_acceptance.py --help
python -B scripts/smoke/integration_acceptance.py --exe bin/ni-sourcebucket-windows-amd64.exe --runtime-root .snow/integration-runtime
```

脚本中任一分组失败会返回非零，输出仅列实际结果；不打印私有响应和凭据。它不是浏览器测试，不覆盖真实云服务、超大 ZIP 内存压力或完整裁剪交互，应与既有 E2E 和浏览器核对一起运行，不能据此宣称整个矩阵通过。

### CurseForge 真实 HTTP 验收

`docs/API.md` 列出官方路径的只读兼容子集、Token 权限、参数与局限性。独立脚本通过真实二进制检查目录、筛选、分页、批量读取、草稿隔离、下载字节和 SHA1、私有缓存、重启 ID 稳定性，以及原生 API / SPA 边界：

```powershell
python -B scripts/smoke/curseforge.py --exe bin/ni-sourcebucket-windows-amd64.exe
# Optional: CURSEFORGE_API_KEY must already exist in this process environment.
python -B scripts/smoke/curseforge.py --exe bin/ni-sourcebucket-windows-amd64.exe --live
```

默认不联网、不需要官方密钥。`--live` 才请求官方 OpenAPI 和公开响应并逐项对照；网络失败、字段类型或目录变化会返回非零。官方密钥仅用于上游请求，不发送至本地服务或写入测试产物。所有临时项目、凭据与 SQLite 均隔离，退出时清理；本地测试不会访问生产数据库。

## 新功能验收矩阵

以下是整合后的验收目标，不是仅凭已有测试数量即可宣称通过的清单。针对最终合并代码运行测试，记录实际提交和失败原因；旧工作树通过不代表当前产物通过。

| 范围               | 正向验收                                                                                              | 必须覆盖的反例                                                                                                                  |
| ------------------ | ----------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------- |
| 游戏版本与发布版本 | 项目创建和发布前可发现适用 Minecraft 版本；发布版本号独立；手工值在保存、重启、列表和详情中保持一致   | 不把资源版本号当作游戏版本；不按逗号拆坏 `[1.20,1.22)`；未知、占位符和推断信息明确提示                                          |
| 自动解析           | Fabric / Quilt 范围，Forge / NeoForge 依赖，旧版 `mcmod.info`，插件与整合包可展示来源和警告           | 插件 `api-version` 只是 API 基线，不能当完整兼容范围；数据包 `pack_format` 不推断精确版本；混合 `assets/` 与 `data/` 不武断分类 |
| 预检与发布         | 上传前解析、人工核对和提交发布状态清晰；预检本身不创建可下载发布                                      | 跨项目越权、重复提交、并发提交和请求取消不得覆盖文件；不要将预检成功描述为已发布                                                |
| 重复发布保护       | 同项目内重复发布版本号或文件名均拒绝，并提示迭代版本号、修改文件名                                    | 同时提交多个 REST / MCP 请求，只能有一个成功；已有对象内容与哈希不变；不同项目允许独立命名                                      |
| MCP 协议与开关     | 初始化、工具发现、工具调用可由 MCP 客户端执行；工坊开关默认关闭                                       | 每次请求都需有效 `Apikey`，不能依靠 Cookie 或初始化会话续权；关闭后旧客户端立即不可用                                           |
| MCP 权限与隔离     | 复用 API Key 的动作、项目、IP、有效期和限流约束                                                       | 撤销、过期、错误项目或缺少动作均拒绝；不允许任意 URL 抓取、本机路径读取或返回存储秘密                                           |
| 归档与图片         | 有界读取元数据，允许有效 PNG / JPEG 等受支持图片                                                      | 目录穿越、重复关键条目、超量条目、声明 / 实际解压膨胀、畸形归档、伪造图片头和巨大像素图片                                       |
| 管理员恢复         | 使用启动配置恢复密码及可选用户名；密码为哈希；旧会话失效                                              | 单独设置新用户名、弱密码、用户名冲突失败时不应部分更新；日志、导出和响应不得泄露恢复秘密                                        |
| 隧道管理移除与代理 | 无旧隧道进程管理界面或控制接口；显式可信代理可解析 IP / HTTPS；可选 Access JWT 与可信入口策略保留     | 伪造转发头不能改变身份或协议；伪造 / 过期 JWT 拒绝；基本设置保存不能静默清除已有策略；API Key 不得管理配置                      |
| 浏览器与隐私       | 桌面 / 移动端、浅色 / 深色主题；资料自动填充可修改；图标 / 头像裁剪、缩放、取消；昵称与用户名分别展示 | 覆盖用户已编辑值、解析结果不确定却无提示、模态框溢出、非内容控件可误选、私有数据被公共缓存                                      |

浏览器测试使用真实内嵌产物，先导航并等待网络空闲，再根据实际 DOM 选择控件。不要为测试关闭 CSP、放宽鉴权、使用生产凭据或终止非测试进程。

## 发布检查

发布前检查最终工作区的差异，运行正式构建、`go vet` 和适用的 race / E2E。核对 Go 版本元数据中的提交标记与工作区状态，确认程序内已有真实前端资源。

源码仓库不跟踪二进制、构建缓存、`.env`、数据库、vault、PEM、测试运行目录或截图。检查准备推送的文件和提交历史，避免把临时凭据、私人目录或生成文件一并发布。项目使用 [MIT License](../LICENSE)，第三方依赖保留原有许可。
