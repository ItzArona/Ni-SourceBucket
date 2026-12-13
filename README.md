# Ni-SourceBucket

一个面向个人使用的 Minecraft 私有文件托管平台。用简洁的 Web 管理台整理 Mod、整合包、资源包、光影与数据包，通过登录、API Token 或限时链接访问文件。

TypeScript / React 前端与 Go 服务一起编译为单个可执行文件，使用 SQLite 保存元数据，可选择本地磁盘、GitHub Releases 或 CNB Releases 存储。

[快速开始](#快速开始) · [部署与配置](docs/deployment.md) · [MCP 发布](docs/mcp.md) · [开发与测试](docs/development.md) · [MIT 许可](LICENSE)

## 功能

- **项目与版本管理**：分类、搜索、上传和下载；识别 Fabric、Quilt、Forge、NeoForge、常见插件和整合包元数据，计算 SHA1 / SHA512。不执行 JAR 内的代码。
- **版本信息分离**：资源发布版本号与适用 Minecraft 游戏版本分别记录；保留文件声明的版本范围，未知信息需人工核对，不将数据包的 `pack_format` 猜成精确游戏版本。
- **私有访问**：管理员登录与 API Token；按动作、项目、IP、有效期和请求频率限制访问，支持撤销凭据。
- **受限下载链接**：设置有效期与使用次数；每次使用重新检查创建者的凭据和权限。
- **多种存储后端**：本地磁盘、GitHub Releases、CNB Releases；GitHub 支持 PAT / App，CNB 仅支持 Personal Token。可按来源优先下载，手动或自动同步副本。
- **管理员资料与恢复**：昵称和登录用户名分开显示，支持头像和项目图标；首次启动可浏览器引导或 `.env` 无界面初始化，忘记凭据时可通过受保护启动配置应急恢复。
- **MCP 发布**：默认关闭的标准 MCP Streamable HTTP 服务；在工坊设置中开启后，每次请求都须提供有效 `Apikey`，复用 API Token 的权限限制，详见 [MCP 文档](docs/mcp.md)。
- **反向代理适配**：可部署在自行配置的 HTTPS 反向代理或外部隧道之后；仅信任显式配置的代理，可选启用可信入口与 Cloudflare Access JWT 校验。不包含 Cloudflared 安装或隧道进程管理。
- **自包含部署**：内嵌响应式 React 管理台和纯 Go SQLite 驱动，运行不需要 Node.js、外置前端服务或 C 工具链。

当前面向单管理员的个人部署，保留自有 `/api/v1` 管理 API，并提供沿用官方 `/v1`、`/v2` 路径的 [CurseForge 只读兼容 API](docs/API.md)，用于访问本实例授权的 Minecraft 项目；不是上游代理，不提供完整 CurseForge 平台功能、Modrinth 兼容 API 或多人协作，也不隶属于 Mojang、Microsoft、Modrinth 或 CurseForge。

## 快速开始

### 下载可执行文件

从 [Releases](https://github.com/ItzArona/Ni-SourceBucket/releases/latest) 下载适合系统的压缩包和同一版本的 `SHA256SUM.txt`。Windows x64 选 `windows-amd64.zip`，Linux x64 选 `linux-amd64.tar.gz`，Apple Silicon Mac 选 `darwin-arm64.tar.gz`（按文件名后缀识别）。

解压前用 PowerShell 的 `Get-FileHash -Algorithm SHA256`、Linux 的 `sha256sum` 或 macOS 的 `shasum -a 256` 计算**压缩包**的摘要，与清单中同名文件一行对照。不一致时不要运行。

将唯一的可执行文件解压到私有可写目录，在该目录的终端中运行 `./ni-sourcebucket`（Windows：`.\ni-sourcebucket.exe`）。打开 <http://127.0.0.1:8480>，使用控制台的初始化 Token 创建管理员。无需另装 Go、Node.js 或数据库。

### Docker / Compose

安装 Docker Engine / Docker Desktop（Linux 容器）及 Compose v2+ 后，在源码根目录运行：

```sh
docker compose up -d --build
docker compose logs sourcebucket
```

默认只发布 `127.0.0.1:8480`。在本机浏览器打开该地址，使用首次启动日志中的初始化 Token 完成设置。数据库、本地文件及自动生成的密钥共同保存在命名卷中，容器以非 root 用户运行。不要删除数据卷；更换公网地址或端口、单独 Docker 部署、备份与升级步骤见 [Docker 部署](docs/deployment.md#docker--compose-部署)。

### 1. 获取源码并构建

需要 **Go 1.24+**、**pnpm 10+**，以及符合 [前端 engines](web/package.json) 的 Node.js：22.x 的 22.12+、24.x 或 26+。正式构建使用 `CGO_ENABLED=0`，无需 C 编译器。

```sh
git clone https://github.com/ItzArona/Ni-SourceBucket.git
cd Ni-SourceBucket
pnpm install
```

快速开发与预览：

```sh
pnpm dev      # 同时启动 Go 后端 (127.0.0.1:8480) 与 Vite 前端热更新 (127.0.0.1:5173)
pnpm build    # 构建前端并编译当前平台的单文件二进制
pnpm preview  # 启动编译后的单文件二进制预览生产态
```

Windows PowerShell 5.1+（正式完整构建含测试）：

```powershell
powershell -NoProfile -File .\scripts\build.ps1 -TargetOS windows -TargetArch amd64
```

Linux amd64 / Bash：

```sh
bash scripts/build.sh linux amd64
```

脚本会安装锁定依赖、构建前端、检查产物、执行测试，再生成 `bin/ni-sourcebucket-<GOOS>-<GOARCH>[.exe]`。其他平台和交叉编译见[开发文档](docs/development.md)。

### 2. 配置并启动

在项目目录中复制配置模板；如果已有 `.env`，直接编辑，不要覆盖现有密钥和设置。

Windows：

```powershell
Copy-Item .env.example .env
# 按需编辑 .env 后启动
.\bin\ni-sourcebucket-windows-amd64.exe -config .env
```

Linux amd64：

```sh
cp .env.example .env
chmod 600 .env
./bin/ni-sourcebucket-linux-amd64 -config .env
```

默认仅监听本机 `127.0.0.1:8480`。打开 <http://127.0.0.1:8480>，使用控制台显示的初始化 Token 创建管理员。密码须为 **12–72 个 UTF-8 字节**。完成初始化前保持本机监听，不要将初始化端点直接暴露到公网。

相对配置、数据和 PEM 路径都以**进程当前工作目录**为基准，而非可执行文件所在目录。部署时选择专用、私有且可写的工作目录；配置键详见 [.env.example](.env.example)。

### 3. 上传和授权

在管理台创建项目并上传文件。资源的发布版本号（例如 `2.4.0`）与适用 Minecraft 游戏版本（例如 `1.21.1`、`>=1.20 <1.21`）是独立信息：自动解析后仍需在发布前核对，缺少声明时手工填写。同项目已有相同发布版本号或文件名时会拒绝发布，请迭代版本号并使用新的文件名，不会静默覆盖旧文件。

需要脚本或客户端访问时，创建最小权限 API Token；只读元数据和下载是不同权限，项目作用域列表为空表示不授予项目访问，`["*"]` 表示显式允许全部项目。MCP 服务另需在工坊设置中显式开启，客户端不能用浏览器 Cookie 替代 `Apikey`。

业务 API 和文件下载均受认证保护；登录、首次初始化和健康检查保留必要入口。限时下载链接本身就是访问凭证，不需要另附登录信息，应像 Token 一样妥善保管。

## 选择存储

| 后端             | 适用方式                                | 主要限制                                     |
| ---------------- | --------------------------------------- | -------------------------------------------- |
| `local`          | 默认保存在本机磁盘                      | 使用应用授权下载，不公开挂载存储目录         |
| `github_release` | 将文件保存到用户控制的私有仓库 Releases | 目标分支须已初始化；受应用及 GitHub 服务限制 |
| `cnb_release`    | 私有仓库 Releases，使用 Personal Token  | 目标分支须已初始化；受 CNB 配额约束          |

源码仓库可以公开，但**用于托管文件的 GitHub / CNB 仓库必须为 private**，建议单独创建。应用拒绝公开或不可写的存储仓库。

客户端先访问 Bucket 鉴权入口：本地副本由 Bucket 提供下载并支持 Range；云端副本返回临时签名地址的 `307` 跳转，**不提供云端文件代理回退**。按速率设置选择已有副本；签名解析失败可尝试下一来源，发出跳转后不会替客户端重试 CDN。外部下载不得携带 Bucket 的 API Key、Authorization 或 Cookie，见 [客户端下载契约](docs/API.md#6-下载缓存与错误)。

GitHub 凭据用于存储访问，不用于本应用登录；App 模式配置 App ID、Installation ID 和 RSA 私钥，不包含浏览器 OAuth 安装向导。权限与配置步骤见[部署文档](docs/deployment.md#github-存储)。

## 部署要点

- 首次启动可通过浏览器引导，也可同时设置 `NSB_INIT_ADMIN_USER` / `NSB_INIT_ADMIN_PASS` 无界面初始化；成功后移除明文初始化凭据。应急恢复使用 `NSB_RESET_ADMIN_PASS` 和可选的 `NSB_RESET_ADMIN_USER`，会撤销旧会话；恢复后立即清除这两个设置并再次重启。
- 自动生成的主密钥和签名密钥保存在 `NSB_DATA_DIR/.vault_keys`，与数据库、文件和配置一起备份。不要在升级时重新生成或覆盖。
- 管理台保存的运行时设置及 GitHub / CNB 凭据保存在 SQLite；重启后恢复这些设置，不会自动写回 `.env`。
- HTTPS、反向代理或外部隧道由部署者配置。保持源站私有监听，仅信任实际代理的 CIDR；转发头不能替代应用认证。
- Windows 部署需配置专用账户和数据目录 ACL；应用文件权限不能替代操作系统访问控制。

详细说明：[配置优先级、密钥、外部代理、API 与备份恢复](docs/deployment.md)。

## 开发与验证

[变更记录](CHANGELOG.md) · [贡献指南](CONTRIBUTING.md) · [提交 Issue](https://github.com/ItzArona/Ni-SourceBucket/issues/new/choose) · [私密报告安全问题](SECURITY.md)

正式构建脚本包含前端类型检查、前端测试、生产资源校验与 Go 全包测试。还可以执行 `go vet`、竞态检测及真实单文件 HTTP / Edge 浏览器 E2E，命令及新功能验收矩阵见[开发文档](docs/development.md)。

本地回归覆盖初始化、登录、上传发布、下载权限、Token 和签名链接撤销、配置重启恢复及桌面 / 移动端操作。供应商网络边界使用受控测试；这不等同于使用真实凭据完成 GitHub 或外部隧道部署验证。交叉编译成功也不代表已在目标系统运行。

## 许可

项目源码采用 [MIT License](LICENSE)，Copyright (c) 2026 ItzArona。第三方依赖保留各自许可；托管文件的版权与分发许可由其权利人决定，上传者应确认自己有权存储和分发。
