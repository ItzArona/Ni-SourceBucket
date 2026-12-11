# Ni-SourceBucket

一个面向个人使用的 Minecraft 私有文件托管平台。用简洁的 Web 管理台整理 Mod、整合包、资源包与光影，通过登录、API Token 或限时链接访问文件。

TypeScript / React 前端与 Go 服务一起编译为单个可执行文件，使用 SQLite 保存元数据，可选择本地磁盘或 GitHub 存储。

[快速开始](#快速开始) · [部署与配置](docs/deployment.md) · [开发与测试](docs/development.md) · [MIT 许可](LICENSE)

## 功能

- **项目与版本管理**：分类、搜索、上传和下载；解析 Fabric、Quilt、Forge、NeoForge 等元数据，计算 SHA1 / SHA512。上传成功即完成发布，不执行 JAR 内的代码。
- **私有访问**：管理员登录与 API Token；按动作、项目、IP、有效期和请求频率限制访问，支持撤销凭据。
- **受限下载链接**：设置有效期与使用次数；每次使用重新检查创建者的凭据和权限。
- **多种存储后端**：本地磁盘、GitHub Releases、仓库 Contents 和加密 Secret Gist；GitHub 支持 PAT 或 App 安装凭据。
- **首次启动引导**：浏览器 onboarding 或 `.env` 无界面初始化；自动生成并持久化所需密钥。
- **隧道适配**：Cloudflared 配置生成、诊断、可信代理与 Cloudflare Access JWT 验证。
- **自包含部署**：内嵌响应式 React 管理台和纯 Go SQLite 驱动，运行不需要 Node.js、外置前端服务或 C 工具链。

当前面向单管理员的个人部署，提供自有 `/api/v1` API；不提供多人协作或 Modrinth / CurseForge 兼容 API，也不隶属于 Mojang、Microsoft、Modrinth 或 CurseForge。

## 快速开始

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

在管理台创建项目并上传文件。需要脚本或客户端访问时，创建最小权限 API Token；只读元数据和下载是不同权限，项目列表为空表示不授予项目访问，`["*"]` 表示显式允许全部项目。

业务 API 和文件下载均受认证保护；登录、首次初始化和健康检查保留必要入口。限时下载链接本身就是访问凭证，不需要另附登录信息，应像 Token 一样妥善保管。

## 选择存储

| 后端              | 适用方式                                | 主要限制                                       |
| ----------------- | --------------------------------------- | ---------------------------------------------- |
| `local`           | 默认保存在本机磁盘                      | 使用应用授权下载，不公开挂载存储目录           |
| `github_release`  | 将文件保存到用户控制的私有仓库 Releases | 目标分支须已初始化；受应用及 GitHub 服务限制   |
| `github_contents` | 私有仓库中的小文件                      | 单对象最多 10 MiB                              |
| `github_gist`     | 经过加密的小文件                        | 加密前最多 512 KiB；仅支持具有 Gist 权限的 PAT |

源码仓库可以公开，但**用于托管文件的 GitHub 仓库必须为 private**，建议单独创建。应用拒绝公开仓库，显式新建的存储仓库也保持 private。Secret Gist 是不公开列出的链接（unlisted），并不是真正的私有存储，因此上传前使用 AES-256-GCM 加密。

GitHub 凭据用于存储访问，不用于本应用登录；App 模式配置 App ID、Installation ID 和 RSA 私钥，不包含浏览器 OAuth 安装向导。权限与配置步骤见[部署文档](docs/deployment.md#github-存储)。

## 部署要点

- 首次启动可通过浏览器引导，也可同时设置 `NSB_INIT_ADMIN_USER` / `NSB_INIT_ADMIN_PASS` 无界面初始化；成功后移除明文初始化凭据。
- 自动生成的主密钥和签名密钥保存在 `NSB_DATA_DIR/.vault_keys`，与数据库、文件和配置一起备份。不要在升级时重新生成或覆盖。
- 管理台保存的运行时设置及 GitHub 凭据保存在 SQLite；重启后恢复这些设置，不会自动写回 `.env`。
- Cloudflared 是单独安装、运行的外部进程。保持源站本机监听，部署 HTTPS，并仅信任实际代理的 CIDR；Access 验证是额外边界，不替代应用认证。
- Windows 部署需配置专用账户和数据目录 ACL；应用文件权限不能替代操作系统访问控制。

详细说明：[配置优先级、密钥、Cloudflared、API 与备份恢复](docs/deployment.md)。

## 开发与验证

正式构建脚本包含前端类型检查、32 项前端测试、生产资源校验与 Go 全包测试。还可以执行 `go vet`、竞态检测及真实单文件 HTTP / Edge 浏览器 E2E，命令见[开发文档](docs/development.md)。

本地回归覆盖初始化、登录、上传发布、下载权限、Token 和签名链接撤销、配置重启恢复及桌面 / 移动端操作。GitHub / Cloudflare 的网络边界使用受控 HTTP 测试；这些测试不等同于使用真实凭据完成云端部署验证。交叉编译成功也不代表已在目标系统运行。

## 许可

项目源码采用 [MIT License](LICENSE)，Copyright (c) 2026 ItzArona。第三方依赖保留各自许可；托管文件的版权与分发许可由其权利人决定，上传者应确认自己有权存储和分发。
