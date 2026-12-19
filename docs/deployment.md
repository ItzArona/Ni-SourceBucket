# 部署与配置

[返回 README](../README.md) · [开发与测试](development.md)

Ni-SourceBucket 面向单管理员的个人部署。先在本机完成初始化，再按需接入自行部署的 HTTPS 反向代理、外部隧道和 GitHub / CNB Releases 存储。源码仓库的公开状态与应用数据的访问权限相互独立。

## 启动与配置优先级

从私有、可写的工作目录运行构建后的程序。唯一配置参数为 `-config <文件路径>`；使用 `-help` 查看帮助。

配置文件路径按以下顺序选择：

1. 命令行 `-config`。
2. 进程环境变量 `NSB_CONFIG`。
3. 当前工作目录中的 `.env`。

`NSB_CONFIG` 必须由进程环境提供，写在 `.env` 中不会改变当前读取的文件。相对 `.env`、数据目录和 GitHub App PEM 路径均相对于**进程当前工作目录**，不是配置文件目录或可执行文件目录。

配置项先读取进程环境，再读取文件，最后使用默认值。显式空环境变量会遮蔽文件值；具有默认值的配置项可能随后回退到其默认值。`.env` 使用应用自己的解析器，不应直接 `source` 为 shell 脚本。

管理台保存的公共 URL、可信代理和默认存储等运行时设置保存在 SQLite，启动时恢复，并优先于对应的初始配置。GitHub / CNB 凭据也在首次导入后由数据库保存和恢复。管理台不会重写 `.env`；监听地址、端口、目录、上传上限和启动秘密等仍需通过启动配置修改并重启。已有数据库中的运行时设置不会因只编辑 `.env` 自动被覆盖。

配置模板见 [`.env.example`](../.env.example)。默认监听 `127.0.0.1:8480`，数据保存在 `./data`；`NSB_MAX_UPLOAD_MB` 接受 1–2048 的整数，单位为 MiB，默认 512。存储后端和文件解析器的限制会另外生效。

| 配置类别                                                   | 修改方式与边界                                                             |
| ---------------------------------------------------------- | -------------------------------------------------------------------------- |
| 监听地址、端口、目录、上传上限、密钥、初始化及应急恢复凭据 | 通过受保护启动配置修改并重启；不是可在浏览器编辑全部 `.env` 的功能         |
| 公共 URL、默认存储、可信代理等运行时设置                   | 管理台保存至 SQLite 并在重启后恢复；不写回 `.env`                          |
| GitHub PAT / App 私钥                                      | 保存后仅返回是否已配置；空白通常表示保留，显式断开才清除，不支持读取原秘密 |

修改公共 URL 前先确认实际入口可达，否则原来的浏览器 Origin 可能无法继续执行写请求。修改可信代理前先确认真实源站 peer，不要为修复访问问题扩大成信任所有地址。

## Docker / Compose 部署

需要 Docker Engine / Docker Desktop（Linux 容器模式）、BuildKit 和 Compose v2+。在源码根目录构建；镜像多阶段编译 React 及 Go，运行阶段不含 Node.js / Go 编译器。基础镜像的标签按系列更新，严格可复现的生产流水线可自行锁定 digest 并安排安全更新。

### Compose

无配置文件也可本机开始：

```sh
docker compose up -d --build
docker compose logs sourcebucket
```

访问 <http://127.0.0.1:8480>，使用首次日志中的初始化 Token 完成引导。日志含一次性秘密，禁止公开分享。健康检查为容器内 `/healthz`，通过 `docker compose ps` 查看；健康状态不是上游云端凭据或代理可用性的证明。

需要自定义时，创建受保护的 `.env`（已有文件直接编辑，不覆盖密钥），可从 `.env.example` 开始。Compose 将配置显式映射到容器环境，固定容器监听 `0.0.0.0:8480`、数据路径 `/data`；宿主仍仅发布回环地址。不要把二进制部署用的 `NSB_HOST=127.0.0.1`、`NSB_DATA_DIR=./data` 等原样应用为容器路径。

- `NSB_PUBLIC_URL`：浏览器实际访问的 HTTP(S) origin，默认 `http://127.0.0.1:8480`。对外部署改成 HTTPS 地址，已有运行时值仍以数据库为准。
- `NSB_PUBLISHED_PORT`：宿主发布端口，默认 `8480`；更改时同时设置匹配的公共地址。
- `NSB_BIND_ADDRESS`：宿主绑定地址，默认 `127.0.0.1`。仅在已配置防火墙和访问边界时变更，初始化完成前不要开放公网。
- GitHub / CNB 凭据可以在管理台保存，无需放进 Compose 文件。若通过 `.env` 初始导入，也属于明文秘密；不得运行会打印秘密的 `docker compose config` 并分享输出，校验只用 `docker compose config --quiet`。
- GitHub App PEM 是运行时文件，不会构建进镜像。可在管理台提交 PEM，或用本地 Compose override 只读挂载为 `/run/secrets/github-app.pem` 并将 `NSB_GITHUB_APP_PRIVATE_KEY_PATH` 设为该**容器路径**；UID/GID `10001:10001` 必须能读取该挂载。

镜像及 Compose 以 UID/GID `10001:10001` 运行，Compose 额外启用只读根文件系统、`/tmp` tmpfs、移除 Linux capabilities、`no-new-privileges`。唯一持久化挂载 `sourcebucket_data:/data` 包含 SQLite（含 WAL/SHM）、blobs 和 `.vault_keys`。新命名卷自动继承镜像 `/data` 所有权；若改成宿主 bind mount，需事先安全设置目录为 UID/GID 10001 所有且可写，不要以 root 运行应用或把权限改为 777。

Compose 默认不传递主机代理变量，Docker 构建过程需要访问镜像仓库、npm 及 Go 模块服务；运行容器需能访问配置的 GitHub / CNB HTTPS API 和资产端点。外部代理须转发 `/api/v1`、`/v1`、`/v2`、`/mcp` 及认证头，不得缓存签名跳转。容器内所见的代理 peer 往往是 Docker bridge 地址，`NSB_TRUSTED_PROXIES` 应填写实际且最小的 CIDR，不要盲目添加所有网段；同机代理可访问宿主发布的回环端口。

### 单独 Docker

下例无需 Compose，使用同一 Dockerfile。`docker run` 的环境覆盖镜像默认值；容器不读取宿主项目中的 `.env`，也不要把该文件 COPY 进镜像。这里不直接使用二进制部署的 `--env-file .env`，避免其中的 loopback 监听和相对数据路径覆盖容器设置。

```sh
docker build -t ni-sourcebucket:local .
docker volume create ni-sourcebucket-data
docker run -d --name ni-sourcebucket --init --restart unless-stopped \
  --read-only --tmpfs /tmp:rw,noexec,nosuid,size=64m \
  --cap-drop ALL --security-opt no-new-privileges=true --pids-limit 100 \
  --stop-timeout 30 \
  -p 127.0.0.1:8480:8480 \
  -e NSB_PUBLIC_URL=http://127.0.0.1:8480 \
  -v ni-sourcebucket-data:/data ni-sourcebucket:local
docker logs ni-sourcebucket
```

PowerShell 5.x 使用单行命令或反引号续行，不使用 Bash 的 `\`。需要部署多个 CPU 架构时可用 `docker buildx build --platform linux/amd64,linux/arm64 --push -t <自己的镜像仓库>:<版本> .`；镜像构建支持 Go 交叉编译，多架构的实际运行仍需分别验证。

### 升级与备份

先停止应用并备份完整数据卷、密钥、配置及云端对象，再执行：

```sh
docker compose build --pull
docker compose up -d --force-recreate
docker compose ps
```

不要并行运行多个实例写同一 SQLite 数据卷。`docker compose down` 默认保留命名卷；**不要运行 `docker compose down -v`、删除数据卷或在升级时更改 Compose project name**，否则可能删除或换到另一份数据库与 vault。设置保存至数据库后，改 `.env` 或重建镜像不会强行覆盖运行时配置和凭据。

停止容器后对完整卷做一致快照，不能只备份数据库文件而漏掉 `.vault_keys` 或未合并的 WAL；恢复时保持同一密钥和完整数据目录。不要在备份日志中输出密钥。改用 bind mount 时保留 UID/GID 与私有权限。容器镜像不含运行时数据，备份镜像不是备份工坊。

维护者可在已构建镜像后执行 `python -B scripts/smoke/docker.py`，它会使用随机 Compose project、随机 loopback 端口和独立数据卷，验证健康、非 root、登录上传、本地 Range 下载和重建后持久化，并且只清理自己创建的测试容器和卷。不会启动用户的默认部署或读取项目 `.env`。

## 首次初始化

### 浏览器引导

保持本机监听，启动后打开 <http://127.0.0.1:8480>。未初始化时，程序会在控制台显示自动生成的初始化 Token；在引导页中填写 Token、用户名和密码。

也可以预设 `NSB_SETUP_TOKEN`，建议使用至少 20 个 ASCII 字符的高强度随机值。自行设置的 Token 不会由程序重新打印。初始化请求通过请求体提交 Token，不应将其放入 URL。初始化完成后，不能通过重复引导更换管理员。

### 无界面初始化

在自己的 `.env` 或秘密管理器中同时设置 `NSB_INIT_ADMIN_USER` 与 `NSB_INIT_ADMIN_PASS`，密码须为 **12–72 个 UTF-8 字节**。二者只在尚未初始化时创建管理员，不是密码重置开关。

确认启动和登录成功后，移除这两个明文初始化设置，再重启验证原管理员仍可登录。不要把真实密码或 Token 写入 shell 历史、Git、CI 日志或公开错误报告。

### 忘记管理员凭据时恢复

需要能控制服务器启动环境或受保护配置文件的权限；浏览器和 API Key 不能发起此恢复。恢复的是现有数据库中的管理员，不是重建数据库或替换 vault 密钥。

1. 停止应用并备份原数据库、文件和密钥，确认使用原来的工作目录、`NSB_DB_PATH` 与密钥配置。
2. 在实际生效的私有 `.env` 或秘密管理器中设置 `NSB_RESET_ADMIN_PASS`，值为新的强密码，须为 **12–72 个 UTF-8 字节**。如还需修改登录名，同时设置 `NSB_RESET_ADMIN_USER`；留空会保留原登录名。只设置新用户名而不提供密码会拒绝启动。
3. 启动应用，使用新凭据重新登录。密码会以 bcrypt 哈希保存，恢复会撤销该管理员的所有旧浏览器会话；由旧会话创建的能力链接也不再可用。不要把恢复误认为 API Key 轮换，怀疑 Key 泄露时应另行撤销。
4. 成功后立即从 `.env` **和实际进程环境 / 秘密管理器**中清除这两个恢复设置，再次重启并验证新凭据仍可登录。恢复开关不会自动消费或删除：保留它们会在每次启动重复重置密码并撤销会话。

显式进程环境优先于 `.env`，所以只清理文件不一定清除了实际恢复凭据。应用只提示发生过恢复，不应打印密码；也不要将真实值写进命令历史、截图、日志或问题反馈。未初始化的新数据库应使用首次引导或 `NSB_INIT_ADMIN_*`，不是用恢复开关初始化。

## 密钥与本机权限

`NSB_MASTER_KEY` 与 `NSB_SIGNING_SECRET` 均为 32 字节，显式配置时使用 64 个十六进制字符。留空时先恢复 `NSB_DATA_DIR/.vault_keys` 中的值；不存在时才生成并持久化。持久化失败会阻止启动。

主密钥用于加密数据库中的 GitHub / CNB 凭据。丢失或替换主密钥会使已有加密数据无法读取；升级应用时不要重新生成密钥。签名密钥也应稳定保存。

真实 `.env`、`.vault_keys`、PAT、私钥、数据库、文件和备份都应保存在私有目录，不能提交到源码仓库。Windows 应使用专用低权限账户，并通过 NTFS ACL 保护配置和数据目录；不要将应用对部分文件的权限处理视为整个数据目录的隔离保证。

## GitHub 存储

本地存储默认启用，无需 GitHub 凭据。需要远端存储时，建议另建一个用户控制的 **private** 仓库，不要把本项目的公开源码仓库作为文件存储目标。

| 后端              | 要求与限制                                                                 |
| ----------------- | -------------------------------------------------------------------------- |
| `github_release`  | 私有、可写仓库，目标分支已有提交；文件受应用上传限制和 GitHub 服务限制约束 |


### PAT

设置 `NSB_GITHUB_AUTH_MODE=pat`，通过秘密管理器或受保护配置提供 `NSB_GITHUB_TOKEN`，`NSB_GITHUB_REPO` 使用 `owner/repo` 格式，分支由 `NSB_GITHUB_BRANCH` 指定。

优先使用只覆盖目标私有仓库、具有 Contents 读写权限的 fine-grained PAT，用于读写 Releases。

### GitHub App 安装凭据

设置 `NSB_GITHUB_AUTH_MODE=app`，并配置：

- `NSB_GITHUB_APP_ID`：App 的数字 ID。
- `NSB_GITHUB_INSTALLATION_ID`：目标安装的数字 ID。
- `NSB_GITHUB_APP_PRIVATE_KEY_PATH`：本机可读、未加密的 RSA PEM 路径，密钥至少 2048 位。
- `NSB_GITHUB_REPO` / `NSB_GITHUB_BRANCH`：目标私有仓库和已初始化的分支。

将 App 安装到目标仓库并授予 Contents 读写权限。这套配置用于访问存储，不是本应用的 OAuth 用户登录或浏览器安装向导。

### 保存、断开与建库

设置页支持更新 GitHub 配置和测试连接。创建存储仓库可在 GitHub 上手动完成，也可通过需要管理员会话与 CSRF 验证的 `POST /api/v1/settings/github/repositories/create` 接口显式创建；当前管理台没有建库按钮。应用拒绝公开或不可写的存储仓库，也不会为了上传自动改变仓库可见性。

使用 App 创建仓库时，仅支持满足相应权限要求的组织安装：all-repository 范围以及 Administration / Contents 写权限。不满足时，可自行创建并初始化私有仓库，再授权 App。

已保存凭据在数据库中加密，HTTP 响应仅提供配置状态。API 中省略认证模式会保留原模式；同一模式下留空秘密会保留原值，明确设置 `auth_mode="none"` 才会断开并清除凭据。原始 `.env` 和 PEM 依然是明文，导入数据库后仍需单独保护。

## CNB 存储

本地始终可用；CNB 连接方式仅支持 Personal Token。配置 `NSB_CNB_AUTH_MODE=pat`、`NSB_CNB_TOKEN`、`NSB_CNB_REPO`、`NSB_CNB_BRANCH`，或在「工坊设置 → CNB 存储」保存。仓库路径支持多级组织，不填写完整网址。预先创建 Private 仓库并初始化目标分支；授权 `repo-basic-info:r`、`repo-code:r`、`repo-release:rw`。令牌加密保存在数据库，留空保留、显式断开清除，不会删除远端文件。

上传使用 Releases 附件的永久保留策略（`ttl=0`），这不代表下载地址永久有效。客户端下载由服务端请求 `share=true` 的限时签名地址，CNB 文档标注有效期 12 小时、最多下载 10 次；重试和分片请求可能消耗次数，不要长期缓存或持久化该地址。官方依据：[CNB OpenAPI](https://api.cnb.cool/)。

## 下载来源与同步

可选存储仅为 `local`、`github_release`、`cnb_release`；未连接的云端不会出现在发布和同步选项里。下载优先级（`NSB_DOWNLOAD_PRIORITY`）为：

- `cnb`：CNB → GitHub → 本地。
- `github`：GitHub → CNB → 本地。
- `local`：本地 → CNB → GitHub。

只选择该版本已经持有的副本，不自动生成文件。云端先在服务端鉴权解析签名地址，再以 `307` 跳转给客户端；本地副本直接由 Bucket 提供并支持 Range / ETag。**不代理云端下载**，供应商只返回文件体而不返回可信签名跳转时按失败处理。签名解析失败可尝试下一已有来源；跳转发出后，客户端需自行处理 CDN 失败并重新请求 Bucket。GitHub 不承诺固定签名有效期。

`NSB_AUTO_SYNC` 支持 `all` / `cloud` / `local` / `github` / `cnb` / `off`。自动同步仅作用于新发布，并排除主来源；默认来源与单独同步到同一来源的选项互斥。已有发布使用「同步文件」按钮。同步失败保留成功的主发布并返回 `sync_failures`，可手动重试；显式同步本身仍需要服务端读取来源文件，不是客户端下载代理回退。

签名 URL 本身是临时访问凭证。不要记录、公开缓存或转发 Bucket 认证头至 CDN。撤销 Bucket Token 或能力链接，不保证已经签发的供应商 URL 立即失效；能力链接的用量代表访问入口消费，云端下载计数代表签名跳转发放，不是 CDN 完整传输证明。

## HTTPS、外部隧道与可信代理

应用不安装或运行 Cloudflared，不生成隧道配置、不管理隧道凭据。旧的隧道进程管理与 Access 管理界面已移除，但服务端保留独立、可选的可信入口策略与 Cloudflare Access JWT 校验；它们不是代理部署或应用登录的替代品。

如需 Cloudflare Tunnel 或其他反向代理，按相应供应商文档在应用之外部署。应用保持 `NSB_HOST=127.0.0.1`，公共地址设为实际 HTTPS origin，例如 `NSB_PUBLIC_URL=https://mods.example.com`。如果源站必须监听局域网，使用防火墙或网络 ACL 限制可连接的代理节点，不能只凭 HTTP 头判断请求来自隧道。

`NSB_TRUSTED_PROXIES` 只填写实际直连源站的代理 CIDR。直接访问且没有反向代理时，应留空；使用同机代理时才按实际需要显式信任 `127.0.0.1/32`、`::1/128`。不要使用 `0.0.0.0/0` 或 `::/0`。升级已有部署时，也应检查管理台中保存的可信代理列表，移除不再使用的代理。

代理必须清洗客户端提交的 `CF-Connecting-IP`、`X-Forwarded-For`、`X-Forwarded-Proto` 等头，再写入可信值。非可信 peer 的转发头不得用于 IP 权限、限流或 Secure Cookie 判断。可信代理应准确传递客户端协议；配置了代理不意味着绕过登录、API Key、项目权限或 CSRF。

可选的 `NSB_CF_REQUIRE_TUNNEL=true` 要求直接连接的 peer 在显式可信代理列表内，且提供有效 `CF-Connecting-IP`；这不是隧道进程检测或隧道身份的密码学证明，仍需 loopback / 防火墙保护源站。配置 `NSB_CF_ACCESS_TEAM_DOMAIN=https://TEAM.cloudflareaccess.com` 与 `NSB_CF_ACCESS_AUDIENCE` 两项后启用 Access JWT 校验，包括 RS256 签名、issuer、audience 和有效期；`NSB_CF_ACCESS_REQUIRE_EMAIL=true` 额外要求经过验证的 email 声明，不能单独用一个邮件头替代 JWT。JWKS 获取需要访问对应 Cloudflare Access 域名。建议先确认外部入口与策略可用，再启用以免锁定自己。

上述安全策略也会持久化在运行时配置中；已有数据库不会因仅编辑 `.env` 而覆盖。管理台保存基本设置时不会清除已有策略：运行时 PUT 中省略或设为 `null` 的 `cf_require_tunnel` / `cf_access_*` 保留原值，只有显式 `false` / 空字符串才会变更对应策略，且仍需通过配置校验。公共 URL、可信代理、默认存储及 MCP 开关仍应以先 GET 后修改的完整快照提交。

### 缓存与隐私

不要给 `/api/`（包括下载、图标、头像与设置）或独立的 `/mcp` 配置公共缓存或 Cache Everything 规则。保留响应的 `Cache-Control`、`CDN-Cache-Control` 和 `Vary`，不要为了缓存删除 Cookie、Apikey 或 Authorization。私有图片的浏览器缓存不等于允许 CDN 缓存；切换身份或撤销权限后，代理不得继续向其他用户返回已缓存内容。

初始化 Token、API Key、会话 Cookie、限时链接参数、GitHub Token 和恢复密码都属于秘密。反向代理、WAF、调试工具与监控日志也必须脱敏，尤其不要记录认证头、完整请求体或带签名参数的下载 URL。

## 游戏版本、元数据与发布

`version_number` 是资源本次发布的标识，例如 `2.4.0`；`mc_versions` 是适用 Minecraft 游戏版本或文件原样声明的范围，例如 `["1.21.1"]`、`["[1.20,1.22)"]`。两者互不替代，多个发布可以支持相同游戏版本。范围中的逗号有含义，不要按普通标签拆分。

项目创建 / 编辑中的 `mc_versions` 与 `loaders` 是项目默认兼容声明。发布前可自动识别并人工修改，最终以该发布保存的值为准；项目的只读 `aggregate_mc_versions` / `aggregate_loaders` 汇总实际发布的声明，不是默认值或经过验证的兼容性保证。历史发布可修改名称、通道、更新说明、游戏版本与加载器；发布版本号和文件名不可编辑，需要新迭代时上传新文件。

自动填充只解析归档元数据，不执行或安装内容，也不保证文件实际可运行。Fabric / Quilt / Forge / NeoForge 的依赖范围保留原意；插件 `api-version` 表示 API 基线，不是完整游戏版本支持范围；数据包和资源包的 `pack_format` 也不能唯一确定精确游戏版本。检查识别结果中的来源、提示和 `compatibility.requires_confirmation`；未知、占位符、冲突或推断结果需人工确认，不能把无证据的值当作自动识别成功。

同一项目内，只要发布版本号 **或** 文件名与已有记录重复，就拒绝创建，不会覆盖存储对象。遇到冲突请迭代发布版本号，并在文件名冲突时重命名输出文件，再重新发布；不要只修改适用游戏版本来尝试覆盖。项目相互独立，但多个客户端仍应协调编辑项目默认值。

图标与头像只支持服务端允许的图片格式和大小；裁剪预览、缩放和取消在浏览器中完成，保存后才替换现有图片。不要使用远程图片 URL 或 SVG 代替受验证的图片上传。昵称是展示名称，不改变登录用户名；应急修改用户名使用上面的恢复步骤。

## MCP 发布

标准 MCP 入口为 `/mcp`，与普通 REST 响应封装不同。默认关闭；管理员在工坊设置中开启后，每次请求都需有效 `Apikey`，包括初始化、通知和工具调用。浏览器 Cookie、Bearer、`X-API-Key`、查询参数或曾经初始化成功的会话都不能替代该请求头。

MCP 复用 API Key 的动作、项目、IP、有效期、撤销和限流策略；Key 不能开启服务或修改管理员配置。发布与检查档案改为先申领一次性上传票据（声明文件名与 sha256/size），再由客户端自己（例如拥有终端的 AI Agent）用 PUT 把原始字节直接流式传到票据地址，不经过 base64，也不接受任意 URL 下载或服务端文件路径。协议版本、工具、票据有效期及错误示例见 [MCP 发布文档](mcp.md)。反向代理对 `/mcp` 和 `/api/v1/uploads/` 必须禁用公共缓存并保护认证头；关闭开关后已连接客户端同样不可继续使用。

## API 与访问控制

业务 API 使用自有 `/api/v1` 协议，成功响应为 `{ "data": ... }`，错误响应为 `{ "error": "..." }`。除登录、首次初始化和健康检查等必要入口外，需要登录、API Token 或下载能力凭证。

在管理台创建最小权限 Token，以 `Authorization: Bearer` 或 `x-api-key` 发送。项目作用域 `[]` 不授予项目访问，`["*"]` 显式授予全部项目；否则填写实际项目 ID。只读版本信息不等于拥有 `download` 权限。

API Token 默认永不过期，仍可随时撤销。`POST /api/v1/tokens` 省略 `expires_at` 或传 `0` 表示不限期，创建和列表响应均返回 `0`；若设置期限，请传未来的 Unix 秒。管理台按浏览器本地时间选择和显示期限。此规则不适用于登录会话或限时分享链接。

空库也可以先接入 MCP。若需通过 MCP 创建首个项目，请勾选「创建与编辑项目」（`projects:write`）并明确选择「全部项目」，在工坊设置中开启 MCP，再按 [MCP 发布文档](mcp.md) 通过 `Apikey` 请求头接入。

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
  --location --proto-redir =https --output artifact.jar \
  "$BASE/api/v1/projects/$PROJECT_ID/versions/$VERSION_ID/download"
```

下载示例仅使用 `Authorization`（curl 跨主机跳转默认会移除），不要改成 `x-api-key` 后盲目跟随外部跳转，也不要使用 `--location-trusted`。本地 HTTP 下载无需重定向；云端 CDN 跳转仅允许 HTTPS。

Windows PowerShell 调用 curl 时使用 `curl.exe` 并按 PowerShell 语法传参，避免旧版 `curl` 别名。

浏览器会话使用 HttpOnly cookie，写操作还需同源 `Origin` 与从 `/api/v1/auth/me` 获取的 `X-CSRF-Token`；管理台自动处理这些请求。API Token 不能用于获取管理员设置、Token 管理或审计管理权限。

限时下载链接是完整访问凭证，泄露 URL 等同泄露下载能力。创建链接需要下载和链接写入权限，链接不能比创建者凭据更晚过期；消费时重新验证凭据、权限和用量。撤销 Token 或退出创建链接的会话后，相应链接会失效。

## 备份、恢复与升级

最简单的一致备份流程是先停止应用，再一起保存：

1. `NSB_DB_PATH` 数据库。若仍存在 SQLite `-wal` / `-shm` 文件，不要只复制 `.db`；应通过一致快照流程处理，在线备份需使用 SQLite backup / checkpoint 工具。
2. `NSB_STORAGE_DIR` 中的完整文件，以及 `NSB_DATA_DIR/.vault_keys`；密钥必须与数据库匹配。
3. `.env`、外部秘密管理器值及 GitHub App PEM。
4. GitHub / CNB Releases 中的远端对象；它们不会因为 SQLite 已备份而自动备份到本地。
5. 自行部署的反向代理或外部隧道配置、凭据和 DNS 策略；这些不由应用代为备份。

备份也包含秘密，使用加密和最小权限存储。恢复时先保持私有监听，恢复相互匹配的数据库、文件、密钥和配置，再验证管理员登录、下载、凭据解密与访问控制。

升级前备份上述数据，停止旧进程后替换可执行文件，保留工作目录与密钥，启动后再验证核心流程。不要用新的初始化配置或自动生成的 vault 覆盖旧数据，也不要把重复初始化当作恢复方式。

## 已知边界

- 当前为单管理员应用，不提供多人协作；提供 [CurseForge 只读兼容子集](API.md)，不是完整第三方平台或上游代理。
- 登录限流为单进程内存实现：每 IP 每 60 秒最多 10 次尝试，重启后重置，不替代外部防爆破策略。
- 项目更新不提供乐观并发控制；多个客户端编辑同一项目时需协调写入。
- GitHub API、存储额度和外部代理可用性受对应服务的权限、条款与限制约束。
- 本地自动化中的供应商 HTTP 测试不等同于真实 GitHub / 外部隧道云端 E2E，部署者仍需使用自己的凭据验证联通与授权。
