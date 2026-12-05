# Ni-SourceBucket

面向自己或小范围可信使用者的 Minecraft Mod、资源包与相关文件私有档案库：单个 Go 服务、SQLite 元数据、本地或 GitHub 存储，以及内嵌 React 管理台。

**它不是公共 Modrinth 服务、不是多用户托管平台，也不提供 Modrinth/Hangar 等第三方兼容 API。** 项目 API 仅为 `/api/v1` 下的自有协议。管理员创建的 Bearer Token 和限时签名链接是受限访问凭证，不是匿名公开下载目录；只有你有权存储和分发的文件才应上传。

## 构建

构建需要 Go 1.24 或更新版本，以及符合 `web/package.json` engines 的 Node.js（22.12+ 的 22.x、24.x 或 26+）和 npm。版本由 `go.mod`、`go.sum`、`web/package-lock.json` 固定；不要用 `npm update` 或 `go get ...@latest` 替代安装。

Windows PowerShell 5.1 或更新版本：

```powershell
powershell -NoProfile -File .\scripts\build.ps1
# 在 Windows 上交叉编译 Linux amd64；测试仍在本机执行
powershell -NoProfile -File .\scripts\build.ps1 -TargetOS linux -TargetArch amd64
```

Linux/macOS 或 Git Bash：

```sh
bash scripts/build.sh
bash scripts/build.sh linux amd64
```

脚本从自身路径定位仓库，任何一条命令失败即停止。执行顺序是 `npm ci` → `npm run build` → 校验 `web/dist` → 前端测试 → `CGO_ENABLED=0 go mod verify/go test` → `CGO_ENABLED=0 go build ./cmd/sourcebucket`，输出为 `bin/ni-sourcebucket-<GOOS>-<GOARCH>[.exe]`。交叉编译时只在本机运行测试，随后构建目标平台二进制。

SQLite 使用 `modernc.org/sqlite` 的纯 Go 驱动；**构建不需要 C 编译器，运行不需要 Node.js、sqlite3 程序、外置前端服务器或 C 工具链**。真实 `web/dist` 编译进二进制；更新前端后必须重新构建 Go 二进制。运行仍需要可写的数据目录，并且远程 GitHub 存储与 Cloudflare 隧道需要网络/外部服务，不能把这些依赖称为离线内置服务。

源码只跟踪 `web/dist/.keep`，不提交 node_modules 或前端产物；因此新 clone 即使未构建前端，`CGO_ENABLED=0 go test ./...` 仍可编译。此时 UI 返回明确的 **503：前端未构建**，不是假页面。Vite 会清空 dist，构建脚本在成功和失败时都保留 `.keep`，并检查产物不含源代码、密钥、dotfile 或 source map。请使用脚本，不要把运行时文件放进 dist；`.keep` 因内层忽略规则仍需常驻跟踪。

## 首次启动

从一个私有、可写的工作目录启动；默认 `.env`、`./data` 及相对 PEM 路径均以**进程当前工作目录**为基准，而非 exe 所在目录。唯一启动参数是 `-config <文件路径>`；省略时依次使用进程环境 `NSB_CONFIG` 或当前目录 `.env`。运行 `ni-sourcebucket.exe -help` 可核对参数；端口等服务设置通过配置键提供，不是命令行开关。

```powershell
Copy-Item .env.example .env
# 编辑 .env 后，在仓库目录启动默认本机 Windows amd64 产物
.\bin\ni-sourcebucket-windows-amd64.exe -config .env
```

```sh
cp .env.example .env
chmod 600 .env
./bin/ni-sourcebucket-linux-amd64 -config .env
```

默认监听 `127.0.0.1:8480`；打开 `http://127.0.0.1:8480`。首次运行使用控制台显示的随机初始化 Token 完成管理员创建，或自己提前设置不少于 20 字符的 `NSB_SETUP_TOKEN`。Token 必须随初始化请求体提交，不能放进 URL。未初始化时先保持 loopback，不要裸露初始化端点；初始化完成后不能靠重复 bootstrap 更换管理员。控制台日志可能含首次初始化凭证，不应公开。

### 无界面初始化

在自己的 `.env` 或秘密管理器中同时设置 `NSB_INIT_ADMIN_USER` 与 `NSB_INIT_ADMIN_PASS`，使用唯一、强密码（**12–72 个 UTF-8 字节**）；二者必须同时出现，仅在尚未初始化时生效。启动成功后删除这两个明文设置，再次启动并验证原管理员可登录。不要把凭证直接写进 shell 历史、Git 或 CI 日志，也不要将它们当作密码重置开关。

`.env.example` 是全部实际启动键的说明；进程环境变量优先于 `.env`，包括显式空值。它不是 shell 脚本，不要直接 `source`。UI 中运行时配置覆盖公共 URL、可信代理、Access 和默认存储；监听端口、目录、上传上限与启动秘密需要重启。`NSB_MAX_UPLOAD_MB` 接受 1–2048 的整数，实际单位 MiB（默认 512）；仓储后端的小文件上限仍会另外生效。

### 密钥与秘密

`NSB_MASTER_KEY`、`NSB_SIGNING_SECRET` 各为 32 字节、64 个十六进制字符。留空时会生成并写入 `NSB_DATA_DIR/.vault_keys`，只有持久化成功才启动；不是默认写回 `.env`。非法显式密钥会报错，不会悄悄换成新密钥。主密钥保护数据库中的 GitHub 凭证和加密 Gist；丢失或随意替换会导致这些数据不能读取。签名密钥也应保持稳定。

真实 `.env`、vault、PAT、私钥、数据库和本地 blobs 都不得入 Git。程序的文件权限不替代 Windows ACL/部署账户隔离；Windows 应由专用低权限账户运行，配置/数据仅允许该账户及管理者访问。不要在打包、截图或错误报告中带上 Token、密码、PEM 或签名 URL。

## 存储与 GitHub 凭据

| 后端              | 凭据/限制                                                                                                                                  |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------ |
| `local`           | 默认；文件保存于 `NSB_STORAGE_DIR`，授权下载经应用完成，不公开挂载 blobs 目录。                                                            |
| `github_release`  | 管理员控制的 **private** 仓库；目标分支必须有提交。受应用上传上限及 GitHub 服务限制约束。                                                  |
| `github_contents` | 同样要求可写 private 仓库；单对象最多 **10 MiB**，不是大文件仓库。                                                                         |
| `github_gist`     | 仅用于很小的文件：加密前最多 **512 KiB**；PAT 必须有 Gist 权限。Secret Gist 是 unlisted，**不是 private**，应用先 AES-256-GCM 加密再上传。 |

`NSB_GITHUB_AUTH_MODE` 是 `none`、`pat` 或 `app`：

- **PAT**：设置 `NSB_GITHUB_TOKEN`，仓库为 `owner/repo` 而非 URL；优先使用只覆盖目标仓库、具有 Contents 读写权限的 fine-grained PAT。Gist 需相应 Gist 写权限，不要默认认为只授权仓库的 Token 就能写 Gist。
- **GitHub App 安装凭据**：数字 App ID、Installation ID、RSA 2048 位以上未加密 PEM。将 App 安装到目标 private 仓库并授予 Contents 读写权限；`.env` 中用 `NSB_GITHUB_APP_PRIVATE_KEY_PATH` 指向进程能读取的本地 PEM。App 安装 Token 不能操作 Gist。
- 这是 **PAT 或 GitHub App installation authentication，不是 OAuth 用户登录**；没有 OAuth client ID/secret 回调授权流程，也不能用这些 GitHub 凭据登录本应用管理员。

设置页可更新 GitHub 配置并测试连接；已保存的秘密只显示已配置状态，不应重新返回明文。导入数据库后的凭据被加密，但原 `.env` 和 PEM 依然是明文，必须单独保护、妥善备份。应用拒绝 public 仓库或缺少写权限的仓库，不会为了上传自动把仓库公开。新建仓库必须明确操作且确认为 private，通常先自行建好并初始化分支更可控。

Gist 的不可猜 URL 不是访问控制：不要上传未加密秘密，不要绕过应用公开 Gist 原文链接，不要删除 `.vault_keys`。私有仓库数据也不会仅因 SQLite 已备份而自动备份到本地。

## 外部 Cloudflared 与 Access

**cloudflared 是外部进程**，不随 Go 二进制打包、不自动安装，也不由服务执行任意 shell 命令。先按 Cloudflare 官方说明在隧道机器上安装、创建 named tunnel 和 DNS；隧道凭据文件只放在该机器上。管理页可提供配置/诊断辅助，但不会替你部署云端策略。

示例配置（将 tunnel ID、外部凭据路径和自己的 hostname 替换为实际值）：

```yaml
tunnel: YOUR-TUNNEL-UUID
credentials-file: /etc/cloudflared/YOUR-TUNNEL-UUID.json
ingress:
  - hostname: mods.example.com
    service: http://127.0.0.1:8480
  - service: http_status:404
```

```sh
cloudflared tunnel --config /etc/cloudflared/config.yml run
```

应用保持 `NSB_HOST=127.0.0.1`，`NSB_PUBLIC_URL=https://mods.example.com`。可信代理配置只允许真实代理节点 CIDR；禁止 `0.0.0.0/0`/`::/0`，代理必须清洗转发头。`NSB_CF_REQUIRE_TUNNEL=true` 只是要求可信 peer 与有效 Cloudflare 头，**HTTP 头不能证明 cloudflared 进程身份**；仍需 loopback 或网络 ACL 阻止直连源站。开启后应通过公网 HTTPS 入口访问应用，而不是伪造 CF 头测试安全边界。

Cloudflare Access 需同时设置：

```dotenv
NSB_CF_ACCESS_TEAM_DOMAIN=https://YOUR-TEAM.cloudflareaccess.com
NSB_CF_ACCESS_AUDIENCE=YOUR-ACCESS-APPLICATION-AUD
NSB_CF_ACCESS_REQUIRE_EMAIL=true
```

服务验证 JWT 的 RS256 签名、固定 issuer、audience 和有效期；不信任未经 JWT 证明的邮箱头。`REQUIRE_EMAIL=true` 还要求有效 JWT 内有 email claim。Access 是外层策略，本应用的管理员/Token 授权仍需满足；在启用前确认你的机器客户端也能满足 Access 策略。确保系统时间准确，能访问固定 Team Domain 的签名公钥端点。

## API 基本使用

以下 Bash 示例调用本应用 `/api/v1`，使用 `curl --fail-with-body`（curl 7.76+）与 JSON 响应 `{ "data": ... }`。Windows PowerShell 请显式用 `curl.exe`，避免旧版 `curl` 别名。敏感变量从秘密管理器/受保护文件获得，不要用真实值替换后提交示例。

```sh
BASE=http://127.0.0.1:8480
curl --fail-with-body "$BASE/healthz"
curl --fail-with-body "$BASE/api/v1/bootstrap/status"

# 用管理台预先创建最小权限 Bearer Token，从秘密管理器取得 NSB_API_TOKEN。
curl --fail-with-body -H "Authorization: Bearer $NSB_API_TOKEN" \
  "$BASE/api/v1/projects"

# 下载指定项目版本；PROJECT_ID/VERSION_ID 是 API 返回的实际标识符。
curl --fail-with-body -H "Authorization: Bearer $NSB_API_TOKEN" \
  --output artifact.jar \
  "$BASE/api/v1/projects/$PROJECT_ID/versions/$VERSION_ID/download"
```

浏览器会话依赖 HttpOnly cookie，非 GET 写操作还需同源 `Origin` 与从 `/api/v1/auth/me` 取得的 `X-CSRF-Token`；不要把 cookie 登录等同于不受限的脚本 Bearer Token。Token 按被授权动作和项目使用，撤销后应立即失效；签名下载链接具有到期/用量约束，泄露 URL 就相当于泄露能力凭证。未经授权的 API 不应返回 HTML；未知 API 路径和丢失 JS/CSS 资源是 404，只有 GET/HEAD 的 HTML 导航可回退到 SPA。

## 备份与恢复

为得到一致快照，最简单可靠的方法是**先停止应用**，再一并备份：

1. `NSB_DB_PATH` 数据库；若停机后仍存在 SQLite `-wal`/`-shm`，不要只复制 `.db`，应按一致快照流程连同处理；在线备份应使用 SQLite backup/checkpoint 工具，不能随意复制正在写的文件。
2. `NSB_STORAGE_DIR` 的完整 blobs，以及 `NSB_DATA_DIR/.vault_keys`；密钥与数据库必须匹配。
3. 实际 `.env`/外部秘密管理器值、GitHub App PEM、GitHub 仓库与 Gist 的远端对象；远端文件需单独备份。
4. Cloudflared 在外部机器上的凭据、部署配置和 Access/DNS 策略记录。

备份本身也含秘密，使用加密和最小权限存储，禁止纳入源码仓库。恢复时先保持私有监听，恢复匹配的 DB/blobs/密钥和配置，再启动并验证管理员登录、本地下载、远端解密与授权；不要先生成新 vault 覆盖旧数据。更换签名密钥可能让已有登录/下载凭证失效，不能当作日常升级步骤。

## 开发验证

```powershell
$env:CGO_ENABLED='0'
go mod verify
go test -mod=readonly -count=1 ./...
go vet ./...
# 可选竞态检查：需要本机 C 编译器；不影响 CGO=0 的正式单文件构建
$env:CGO_ENABLED='1'
go test -mod=readonly -race -count=1 ./...
```

```sh
CGO_ENABLED=0 go test -mod=readonly -count=1 ./...
CGO_ENABLED=1 go test -mod=readonly -race -count=1 ./...
```

### 真实二进制 smoke / 浏览器验证

先运行构建脚本。`scripts/smoke/e2e.py` 使用 Python Playwright 和已安装的 Edge（默认 `msedge` channel，也可用 `--browser-channel chrome`），**启动实际 Go exe**，不使用前端开发服务或契约桩。它在 `--runtime-root` 下创建随机私有运行目录、loopback 端口与凭证，使用真实 SQLite 和本地存储，验证初始化/登录/CSRF、写权限 PATCH、Fabric JAR 发布与哈希、下载与 Token/链接权限、脱敏配置重启恢复，以及桌面/移动端浏览器交互。结束或断言失败时精确停止该测试 exe，并删除临时配置、密钥与数据；不要把运行目录设成生产 data。

```powershell
# Python 环境需预先安装 playwright；使用本机 Edge，无需下载 Chromium
python scripts/smoke/e2e.py --exe bin/ni-sourcebucket-windows-amd64.exe --runtime-root .snow/smoke-runtime
```

可选 `--artifacts .snow/smoke-artifacts` 仅保存不含凭证的截图；测试产物不得入 Git。没有实际 GitHub/Cloudflare 云端凭据时，smoke 不伪称完成真实供应商上传或隧道/Access E2E；Go 存储/边界测试使用受控 HTTP 服务覆盖这些路径，但不等同于线上联通验证。

发布前必须在**最终合并工作区**重新执行构建脚本，确保二进制嵌入的是最终真实前端产物，再进行初始化、登录、上传/下载、Token/签名链接撤销以及浏览器验证。源码测试编译成功不代表产物内已有可用 UI；仅有 `.keep` 的二进制明确返回 503。
