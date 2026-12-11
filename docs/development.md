# 开发与测试

[返回 README](../README.md) · [部署与配置](deployment.md)

## 环境

- Go 1.24 或更新版本。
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

| 路径                  | 职责                                    |
| --------------------- | --------------------------------------- |
| `cmd/sourcebucket`    | 启动入口、组件接线与服务生命周期        |
| `internal/config`     | 启动配置、密钥持久化与运行时设置        |
| `internal/database`   | SQLite、迁移和数据访问                  |
| `internal/security`   | 初始化、登录、Token、签名链接和加密凭据 |
| `internal/server`     | HTTP API、权限边界与文件发布流程        |
| `internal/storage`    | 本地磁盘与 GitHub 存储后端              |
| `internal/minecraft`  | 有界 ZIP / JAR 元数据解析与文件哈希     |
| `internal/cloudflare` | 可信代理、Access 验证、隧道配置与诊断   |
| `web/src`             | React 管理台                            |
| `web/embed.go`        | 编译产物嵌入与 SPA 静态资源处理         |
| `scripts`             | 正式构建、资源检查与真实单文件 E2E      |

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

Go / PowerShell：

```powershell
$env:CGO_ENABLED='0'
go mod verify
go test -mod=readonly -count=1 ./...
go vet ./...
```

Go / Bash：

```sh
CGO_ENABLED=0 go mod verify
CGO_ENABLED=0 go test -mod=readonly -count=1 ./...
CGO_ENABLED=0 go vet ./...
```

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

GitHub / Cloudflare 相关 Go 测试使用受控 HTTP 服务，不需要真实凭据。这验证协议和边界处理，不代表线上上传、隧道或 Access 策略已完成联通验证。正式部署仍需使用自己的凭据验证。

## 发布检查

发布前检查最终工作区的差异，运行正式构建、`go vet` 和适用的 race / E2E。核对 Go 版本元数据中的提交标记与工作区状态，确认程序内已有真实前端资源。

源码仓库不跟踪二进制、构建缓存、`.env`、数据库、vault、PEM、测试运行目录或截图。检查准备推送的文件和提交历史，避免把临时凭据、私人目录或生成文件一并发布。项目使用 [MIT License](../LICENSE)，第三方依赖保留原有许可。
