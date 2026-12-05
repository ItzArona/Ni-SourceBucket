# 部署与配置

[返回 README](../README.md) · [开发与测试](development.md)

Ni-SourceBucket 面向单管理员的个人部署。先在本机完成初始化，再按需接入外部 HTTPS、Cloudflared 和 GitHub 存储。源码仓库的公开状态与应用数据的访问权限相互独立。

## 启动与配置优先级

从私有、可写的工作目录运行构建后的程序。唯一配置参数为 `-config <文件路径>`；使用 `-help` 查看帮助。

配置文件路径按以下顺序选择：

1. 命令行 `-config`。
2. 进程环境变量 `NSB_CONFIG`。
3. 当前工作目录中的 `.env`。

`NSB_CONFIG` 必须由进程环境提供，写在 `.env` 中不会改变当前读取的文件。相对 `.env`、数据目录和 GitHub App PEM 路径均相对于**进程当前工作目录**，不是配置文件目录或可执行文件目录。

配置项先读取进程环境，再读取文件，最后使用默认值。显式空环境变量会遮蔽文件值；具有默认值的配置项可能随后回退到其默认值。`.env` 使用应用自己的解析器，不应直接 `source` 为 shell 脚本。

管理台保存的公共 URL、可信代理、Access 和默认存储设置保存在 SQLite，启动时恢复，并优先于对应的初始配置。GitHub 凭据也在首次导入后由数据库保存和恢复。管理台不会重写 `.env`；监听地址、端口、目录、上传上限和启动秘密等仍需通过启动配置修改并重启。

配置模板见 [`.env.example`](../.env.example)。默认监听 `127.0.0.1:8480`，数据保存在 `./data`；`NSB_MAX_UPLOAD_MB` 接受 1–2048 的整数，单位为 MiB，默认 512。存储后端和文件解析器的限制会另外生效。

## 首次初始化

### 浏览器引导

保持本机监听，启动后打开 <http://127.0.0.1:8480>。未初始化时，程序会在控制台显示自动生成的初始化 Token；在引导页中填写 Token、用户名和密码。

也可以预设 `NSB_SETUP_TOKEN`，建议使用至少 20 个 ASCII 字符的高强度随机值。自行设置的 Token 不会由程序重新打印。初始化请求通过请求体提交 Token，不应将其放入 URL。初始化完成后，不能通过重复引导更换管理员。

### 无界面初始化

在自己的 `.env` 或秘密管理器中同时设置 `NSB_INIT_ADMIN_USER` 与 `NSB_INIT_ADMIN_PASS`，密码须为 **12–72 个 UTF-8 字节**。二者只在尚未初始化时创建管理员，不是密码重置开关。

确认启动和登录成功后，移除这两个明文初始化设置，再重启验证原管理员仍可登录。不要把真实密码或 Token 写入 shell 历史、Git、CI 日志或公开错误报告。

## 密钥与本机权限

`NSB_MASTER_KEY` 与 `NSB_SIGNING_SECRET` 均为 32 字节，显式配置时使用 64 个十六进制字符。留空时先恢复 `NSB_DATA_DIR/.vault_keys` 中的值；不存在时才生成并持久化。持久化失败会阻止启动。

主密钥用于加密数据库中的 GitHub 凭据和 Secret Gist 内容。丢失或替换主密钥会使已有加密数据无法读取；升级应用时不要重新生成密钥。签名密钥也应稳定保存。

真实 `.env`、`.vault_keys`、PAT、私钥、数据库、文件和备份都应保存在私有目录，不能提交到源码仓库。Windows 应使用专用低权限账户，并通过 NTFS ACL 保护配置和数据目录；不要将应用对部分文件的权限处理视为整个数据目录的隔离保证。

## GitHub 存储

本地存储默认启用，无需 GitHub 凭据。需要远端存储时，建议另建一个用户控制的 **private** 仓库，不要把本项目的公开源码仓库作为文件存储目标。

| 后端              | 要求与限制                                                                 |
| ----------------- | -------------------------------------------------------------------------- |
| `github_release`  | 私有、可写仓库，目标分支已有提交；文件受应用上传限制和 GitHub 服务限制约束 |
| `github_contents` | 私有、可写仓库；单对象最多 10 MiB，下载使用保存的不可变 blob SHA           |
| `github_gist`     | 加密前最多 512 KiB；仅支持具有 Gist 权限的 PAT，内容先经 AES-256-GCM 加密  |

Secret Gist 只是 unlisted，持有链接的人可以访问远端内容，不具备私有仓库的访问控制。保留加密密钥与数据库元数据，不要把 Gist 原始链接当作应用授权的替代方式。

### PAT

设置 `NSB_GITHUB_AUTH_MODE=pat`，通过秘密管理器或受保护配置提供 `NSB_GITHUB_TOKEN`，`NSB_GITHUB_REPO` 使用 `owner/repo` 格式，分支由 `NSB_GITHUB_BRANCH` 指定。

仓库存储优先使用只覆盖目标仓库、具有 Contents 读写权限的 fine-grained PAT。Gist 需要相应的 Gist 权限；不要假设仅授权仓库的 Token 也能写入 Gist。

### GitHub App 安装凭据

设置 `NSB_GITHUB_AUTH_MODE=app`，并配置：

- `NSB_GITHUB_APP_ID`：App 的数字 ID。
- `NSB_GITHUB_INSTALLATION_ID`：目标安装的数字 ID。
- `NSB_GITHUB_APP_PRIVATE_KEY_PATH`：本机可读、未加密的 RSA PEM 路径，密钥至少 2048 位。
- `NSB_GITHUB_REPO` / `NSB_GITHUB_BRANCH`：目标私有仓库和已初始化的分支。

将 App 安装到目标仓库并授予 Contents 读写权限。App 安装 Token 不支持 Gist；这套配置用于访问存储，不是本应用的 OAuth 用户登录或浏览器安装向导。

### 保存、断开与建库

设置页支持更新 GitHub 配置和测试连接。创建存储仓库可在 GitHub 上手动完成，也可通过需要管理员会话与 CSRF 验证的 `POST /api/v1/settings/github/repositories/create` 接口显式创建；当前管理台没有建库按钮。应用拒绝公开或不可写的存储仓库，也不会为了上传自动改变仓库可见性。

使用 App 创建仓库时，仅支持满足相应权限要求的组织安装：all-repository 范围以及 Administration / Contents 写权限。不满足时，可自行创建并初始化私有仓库，再授权 App。

已保存凭据在数据库中加密，HTTP 响应仅提供配置状态。API 中省略认证模式会保留原模式；同一模式下留空秘密会保留原值，明确设置 `auth_mode="none"` 才会断开并清除凭据。原始 `.env` 和 PEM 依然是明文，导入数据库后仍需单独保护。

## Cloudflared 与 Cloudflare Access

### 隧道入口

Cloudflared 是**外部进程**，不包含在 Go 可执行文件中，也不由应用安装或管理生命周期。按 [Cloudflare 官方文档](https://developers.cloudflare.com/cloudflare-one/networks/connectors/cloudflare-tunnel/) 安装客户端、创建 named tunnel 并配置 DNS。管理台提供配置生成和诊断辅助。

以下为本地管理隧道的示例，替换 tunnel ID、凭据文件和域名后使用：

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

应用保持 `NSB_HOST=127.0.0.1`，并设置 `NSB_PUBLIC_URL=https://mods.example.com`。可信代理 CIDR 只包含实际代理节点，不使用 `0.0.0.0/0` 或 `::/0`；代理还须清洗转发头。

`NSB_CF_REQUIRE_TUNNEL=true` 要求请求来自可信 peer 且具有有效的 Cloudflare 转发头，开启后直接访问本机入口可能被拒绝。HTTP 头不能证明 cloudflared 进程身份，仍需 loopback 绑定或网络 ACL 保护源站。

### Access 验证

同时配置 Team Domain 和应用 Audience：

```dotenv
NSB_CF_ACCESS_TEAM_DOMAIN=https://YOUR-TEAM.cloudflareaccess.com
NSB_CF_ACCESS_AUDIENCE=YOUR-ACCESS-APPLICATION-AUD
NSB_CF_ACCESS_REQUIRE_EMAIL=true
```

服务验证 RS256 签名、固定 issuer、audience 和令牌有效期；不信任未经 JWT 证明的邮箱头。`REQUIRE_EMAIL=true` 还要求有效 JWT 内包含 email claim。

Access 边界覆盖 API、前端与健康检查，不能替代应用登录或 API Token。启用前确认机器客户端也能满足 Access 策略。系统时间须准确，服务须能够访问所配置 Team Domain 的签名公钥端点。

## API 与访问控制

业务 API 使用自有 `/api/v1` 协议，成功响应为 `{ "data": ... }`，错误响应为 `{ "error": "..." }`。除登录、首次初始化和健康检查等必要入口外，需要登录、API Token 或下载能力凭证。

在管理台创建最小权限 Token，以 `Authorization: Bearer` 或 `x-api-key` 发送。项目作用域 `[]` 不授予项目访问，`["*"]` 显式授予全部项目；否则填写实际项目 ID。只读版本信息不等于拥有 `download` 权限。

以下为 Bash 示例，需 curl 7.76+。`NSB_API_TOKEN` 从秘密管理器或受保护文件提供，不应将真实值写入文档或提交记录：

```sh
BASE=http://127.0.0.1:8480
: "${NSB_API_TOKEN:?Provide an API token through a protected environment}"

curl --fail-with-body -H "Authorization: Bearer $NSB_API_TOKEN" \
  "$BASE/api/v1/projects"

# PROJECT_ID 和 VERSION_ID 使用接口返回的实际 ID。
: "${PROJECT_ID:?Select a project ID}"
: "${VERSION_ID:?Select a version ID}"
curl --fail-with-body -H "Authorization: Bearer $NSB_API_TOKEN" \
  --output artifact.jar \
  "$BASE/api/v1/projects/$PROJECT_ID/versions/$VERSION_ID/download"
```

Windows PowerShell 调用 curl 时使用 `curl.exe` 并按 PowerShell 语法传参，避免旧版 `curl` 别名。

浏览器会话使用 HttpOnly cookie，写操作还需同源 `Origin` 与从 `/api/v1/auth/me` 获取的 `X-CSRF-Token`；管理台自动处理这些请求。API Token 不能用于获取管理员设置、Token 管理或审计管理权限。

限时下载链接是完整访问凭证，泄露 URL 等同泄露下载能力。创建链接需要下载和链接写入权限，链接不能比创建者凭据更晚过期；消费时重新验证凭据、权限和用量。撤销 Token 或退出创建链接的会话后，相应链接会失效。

## 备份、恢复与升级

最简单的一致备份流程是先停止应用，再一起保存：

1. `NSB_DB_PATH` 数据库。若仍存在 SQLite `-wal` / `-shm` 文件，不要只复制 `.db`；应通过一致快照流程处理，在线备份需使用 SQLite backup / checkpoint 工具。
2. `NSB_STORAGE_DIR` 中的完整文件，以及 `NSB_DATA_DIR/.vault_keys`；密钥必须与数据库匹配。
3. `.env`、外部秘密管理器值及 GitHub App PEM。
4. GitHub 仓库和 Gist 中的远端对象；它们不会因为 SQLite 已备份而自动备份到本地。
5. Cloudflared 的凭据和部署配置，以及 Access / DNS 策略记录。

备份也包含秘密，使用加密和最小权限存储。恢复时先保持私有监听，恢复相互匹配的数据库、文件、密钥和配置，再验证管理员登录、下载、远端解密与访问控制。

升级前备份上述数据，停止旧进程后替换可执行文件，保留工作目录与密钥，启动后再验证核心流程。不要用新的初始化配置或自动生成的 vault 覆盖旧数据，也不要把重复初始化当作恢复方式。

## 已知边界

- 当前为单管理员应用，不提供多人协作或第三方平台兼容 API。
- 登录限流为单进程内存实现：每 IP 每 60 秒最多 10 次尝试，重启后重置，不替代外部防爆破策略。
- 项目更新不提供乐观并发控制；多个客户端编辑同一项目时需协调写入。
- GitHub API、存储额度和 Cloudflare 可用性受对应服务的权限、条款与限制约束。
- 本地自动化中的供应商 HTTP 测试不等同于真实 GitHub / Cloudflare 云端 E2E，部署者仍需使用自己的凭据验证联通与授权。
