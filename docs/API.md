# CurseForge API 接入说明

[返回 README](../README.md) · [部署与访问控制](deployment.md) · [MCP 发布](mcp.md)

Ni-SourceBucket 提供 Minecraft 的 **CurseForge Core API 只读兼容子集**。请求沿用官方 `/v1/...` 和 `/v2/...` 路径、参数名、数字 ID 与 JSON 对象，不额外增加 `/api/v1/curseforge` 等私有路由。已有 `/api/v1` 管理接口和 `/mcp` 保持独立。

此接口读取**当前实例内、调用者已获授权的项目及已发布版本**，不是 `api.curseforge.com` 的代理。它不会搜索上游项目、转发密钥或把本地文件发布到 CurseForge，也不代表完整平台或任意第三方启动器都能无修改接入。

## 1. 地址、鉴权与最小权限

将客户端的 CurseForge 服务地址配置为实例源站，例如 `https://bucket.example`，不要在其后重复拼接 `/api/v1` 或 `/v1`。需要能自定义服务地址以及为元数据、图标和下载请求添加认证头的客户端；硬编码官方域名或只能匿名下载的客户端不能直接使用。

推荐使用官方同名请求头，但填入的是 **Ni-SourceBucket API Token**：

```http
Accept: application/json
x-api-key: <NI_SOURCEBUCKET_API_TOKEN>
```

- 在管理台创建 Token，配置 IP、速率和项目作用域。到期时间可选，默认永不过期，可随时撤销。项目作用域使用**原生项目字符串 ID**，不是兼容 `modId`；空列表不授予访问，`["*"]` 才表示显式允许全部项目。
- 所有兼容路由至少需要 `projects:read` 和非空项目作用域。查询文件另需 `versions:read`；获取 `download-url` 及实际下载还需 `download`。建议只为下载客户端授予这三个动作。
- 只有 `projects:read` 时可发现项目，但 `latestFiles`、`latestFilesIndexes` 为空，`mainFileId` 为 `0`；按发布版本筛选时不会借用项目默认值暴露文件信息。
- `Authorization: Bearer <token>` 也可用。它与 `x-api-key` **二选一**，同时发送会返回 `401`。请求头大小写不敏感。
- 浏览器登录 Cookie 不能代替兼容路由的 API Token。POST 批量查询虽用 POST，仍为只读；使用 Token 时不需浏览器 CSRF Token。
- 本地 Token 的撤销、过期、IP 限制和每分钟配额同样生效。一次 HTTP 请求只计一次配额，不会因多次动作检查重复扣减。
- **不要向本实例发送 CurseForge 官方密钥。** `CURSEFORGE_API_KEY` 仅用于开发者可选的官方在线对照测试，服务运行时不需要该变量。

设置正确的公共 URL（管理台运行时设置 / 初始 `NSB_PUBLIC_URL`），返回的 `websiteUrl`、图标和下载 URL 会使用这个地址。使用反向代理或自行部署的 Cloudflared 时，须原样转发 `/v1`、`/v2`、`/api/v1` 和认证头，不要将未知 API 路径重写为 SPA。

## 2. 已实现的官方路径

Minecraft 的官方 `gameId` 固定为 `432`。成功响应为 `{ "data": ... }`；只有表中注明分页的集合额外带 `pagination`。

| 方法与路径                                         | 行为                                                                | 额外权限                       |
| -------------------------------------------------- | ------------------------------------------------------------------- | ------------------------------ |
| `GET /v1/games`                                    | 仅返回 Minecraft，支持分页                                          | 无                             |
| `GET /v1/games/432`                                | Minecraft 游戏对象；其他游戏返回 404                                | 无                             |
| `GET /v1/games/432/version-types`                  | 官方版本类型目录                                                    | 无                             |
| `GET /v1/games/432/versions`                       | V1 分组：`{type, versions: ["1.21.1", ...]}`                        | 无                             |
| `GET /v2/games/432/versions`                       | V2 分组：`{type, versions: [{id, slug, name}, ...]}`                | 无                             |
| `GET /v1/categories?gameId=432`                    | 官方 class / category 目录，不分页                                  | 无                             |
| `GET /v1/mods/search?gameId=432`                   | 在 Token 可见项目内搜索、筛选和分页                                 | 按文件筛选时需 `versions:read` |
| `GET /v1/mods/{modId}`                             | 数字 ID 对应的本地项目                                              | 文件字段需 `versions:read`     |
| `GET /v1/mods/{modId}/description`                 | 字符串描述，不分页                                                  | 无                             |
| `GET /v1/mods/{modId}/files`                       | 仅已发布版本，支持筛选和分页                                        | `versions:read`                |
| `GET /v1/mods/{modId}/files/{fileId}`              | 与指定项目匹配的已发布文件                                          | `versions:read`                |
| `GET /v1/mods/{modId}/files/{fileId}/changelog`    | 字符串更新日志                                                      | `versions:read`                |
| `GET /v1/mods/{modId}/files/{fileId}/download-url` | `{ "data": "https://bucket.example/api/v1/versions/.../download" }` | `versions:read`、`download`    |
| `POST /v1/mods`                                    | 按 `modIds` 批量获取项目                                            | 文件字段需 `versions:read`     |
| `POST /v1/mods/files`                              | 按 `fileIds` 批量获取已发布文件                                     | `versions:read`                |

此表中“额外权限”均以 `projects:read` 和相应项目作用域为前提。未授权项目不出现在搜索或批量结果中，直接读取不可见项目返回 `404`。草稿不出现在任何文件列表、详情、批量结果、最新文件字段或版本筛选中，即使 Token 由管理员创建也不例外。

## 3. 查询与分页

### 通用分页

`/v1/games`、项目搜索、项目文件列表支持：

- `index`：从 `0` 开始，默认 `0`。
- `pageSize`：默认 `50`，范围 `1..50`。
- `index + pageSize <= 10000`。非法数字或越界返回 `400`。
- 授权和筛选先于分页；合法但超出结果末尾的页返回 `data: []`，不会截成最后一页或报内部错误。

```json
{
  "data": [],
  "pagination": {
    "index": 100,
    "pageSize": 10,
    "resultCount": 0,
    "totalCount": 2
  }
}
```

`totalCount` 只计算调用者可见且匹配筛选的记录，不能用来探测未授权项目。类别和版本目录以及批量查询没有 `pagination`。

### 项目搜索

| 参数                | 支持规则                                                                                        |
| ------------------- | ----------------------------------------------------------------------------------------------- |
| `gameId`            | 必填，必须为 `432`                                                                              |
| `classId`           | 项目大类 ID；映射见下文                                                                         |
| `categoryId`        | 单个类别 ID；类别按项目类型和标签映射                                                           |
| `categoryIds`       | JSON 数组字符串，最多 10 个；覆盖 `categoryId`，数组内为 OR                                     |
| `searchFilter`      | 在名称、简介和标签中进行不区分大小写的子串搜索                                                  |
| `slug`              | 不区分大小写的完整 slug 匹配                                                                    |
| `gameVersion`       | 匹配已发布文件声明的 Minecraft 版本                                                             |
| `gameVersions`      | JSON 数组字符串，最多 4 个；覆盖 `gameVersion`，数组内为 OR                                     |
| `modLoaderType`     | 官方枚举：`0` Any、`1` Forge、`2` Cauldron、`3` LiteLoader、`4` Fabric、`5` Quilt、`6` NeoForge |
| `modLoaderTypes`    | JSON 数组字符串，最多 5 个；覆盖 `modLoaderType`，数组内为 OR                                   |
| `gameVersionTypeId` | 官方版本组的类型 ID，可从版本目录查询                                                           |
| `sortField`         | 官方枚举 `1..13`；本地有数据的排序字段见下表                                                    |
| `sortOrder`         | `asc` / `desc`，省略时为 `asc`                                                                  |
| `index`、`pageSize` | 同通用分页                                                                                      |

数组必须 URL 编码，例如 `gameVersions=["1.21.1","1.20.1"]`、`modLoaderTypes=[4,6]`；不是逗号分隔值或重复查询参数。游戏版本与加载器会在**同一个已发布文件**上同时匹配，不会把不同文件的声明拼成虚假兼容性。支持单独按加载器搜索，与在线 Core API 实测行为一致。

本地保留版本声明的原意，采用不区分大小写的声明值匹配，**不将版本范围展开为一组猜测版本**。例如 `[1.20,1.22)` 不会自动被当作精确的 `1.21.1`；需发布者确认并录入明确适用版本。

| `sortField`                          | 官方含义                                                                              | 本地行为                               |
| ------------------------------------ | ------------------------------------------------------------------------------------- | -------------------------------------- |
| `2`、`6`                             | Popularity / TotalDownloads                                                           | 按本地下载数                           |
| `3`                                  | LastUpdated                                                                           | 按项目更新时间                         |
| `4`                                  | Name                                                                                  | 按名称，不区分大小写                   |
| `7`                                  | Category                                                                              | 按本地映射的 class ID                  |
| `11`                                 | ReleasedDate                                                                          | 按项目创建时间近似；不代表上游发布时间 |
| `1`、`5`、`8`、`9`、`10`、`12`、`13` | Featured / Author / GameVersion / EarlyAccess / FeaturedReleased / Rating / Relevancy | 本地无相应排名信号，视为同值           |

默认 `sortField=1`。所有排序的同值项均以原生 ID 升序稳定排序，保证分页不因相等值或反复请求而随机变化。不能把本地下载排序理解成 CurseForge 全站热度、评分、收益或推荐结果。

### 类别、文件和描述

- 类别：`classesOnly=true` 仅返回大类；省略或 `false` 返回全部。`classId=6` 返回属于 Mods 的子类别，不包含根类别 `id=6` 本身。布尔值使用小写 `true` / `false`。
- 文件列表：支持 `gameVersion`、`modLoaderType`、`gameVersionTypeId` 和分页；支持重复 `releaseTypes`，例如 `releaseTypes=1&releaseTypes=2`。发布通道为 `1` Release、`2` Beta、`3` Alpha；文件列表按创建时间倒序，同值用原生 ID 稳定排序。
- 描述：默认将本地纯文本 HTML 转义并包装为 `<p>` / `<br>`。`raw=true`、`stripped=true` 或 `markup=true` 返回原始存储文本；本地没有独立富文本格式，三者不是三套转换器。`lang` 接受但不翻译。更新日志使用相同的安全 HTML 包装。
- 不支持的已知搜索参数 `authorId`、`primaryAuthorId`、`clientCompatible`、`PremiumType`、`modsSearchEnhancedFeatures` 返回 `400`。文件列表的 `platformType`、`clientCompatible`、`olderThanProjectFileId`、`gameVersions`、`modLoaderTypes` 同样返回 `400`。未列出的参数不保证实现语义，客户端应只依赖本文列出的参数。

## 4. 批量读取

请求采用 `Content-Type: application/json`，数字均来自本实例前面的查询结果：

```http
POST /v1/mods
x-api-key: <NI_SOURCEBUCKET_API_TOKEN>
Content-Type: application/json

{"modIds":[1,2],"filterPcOnly":true}
```

```http
POST /v1/mods/files
x-api-key: <NI_SOURCEBUCKET_API_TOKEN>
Content-Type: application/json

{"fileIds":[3,4],"signResponse":false}
```

- `modIds` / `fileIds` 必须包含 1–50 个正 int32 数字，不接受原生 UUID；空数组、负数、超界或超量返回 `400`。
- 成功形状为 `{ "data": [...] }`，无分页。不应依赖文件批量结果顺序；以返回的 `id` 关联。未知、未授权、草稿或不匹配的记录直接省略。
- `filterPcOnly` 可省略或为 `null` / `true` / `false`。本地只提供 PC Minecraft，不因此扩大或缩小可见项目集。
- 非空 `devModIds` 与 `signResponse=true` 不支持并返回 `400`；不会伪造官方开发项目或签名响应。

## 5. ID、数据映射与目录快照

### ID 与升级

原生项目和版本继续使用字符串 ID。兼容 API 为它们分配**单独的正 int32 数字 ID**，持久化在同一个 SQLite 数据库中；同一记录跨进程重启保持一致，并发分配不冲突。数字可能有间隔，不应预测或写死；项目 ID 与文件 ID 不可混用。

这些不是 CurseForge 上游 ID：向本地发送上游某个 `modId` 不会导入或查询那个项目。仅本地记录获得兼容 ID 也不代表它已通过 CurseForge 审核或被上游收录。备份、迁移和恢复时必须保留整个数据库，包括 ID 映射；新建数据库后不保证原数字保持不变。

本次数据库 schema 升级到 `4`，应用自动迁移旧库并保留原内容与发布状态。升级前按[备份流程](deployment.md#备份恢复与升级)保存一致快照；旧应用不能直接打开较新 schema，不要在未验证备份的情况下尝试降级。

### 项目与文件

| 本地项目类型                     | CurseForge class ID |
| -------------------------------- | ------------------- |
| `mod`（及未知类型的默认映射）    | `6` Mods            |
| `modpack`                        | `4471` Modpacks     |
| `resourcepack` / `resource-pack` | `12` Resource Packs |
| `shader` / `shaders`             | `6552` Shaders      |
| `datapack` / `data-pack`         | `6945` Data Packs   |
| `plugin` / `bukkit-plugin`       | `5` Bukkit Plugins  |
| `world`                          | `17` Worlds         |

类别标签可匹配同 class 下的官方类别数字 ID、名称或 slug；未匹配子类别时使用根类别。映射不会自动修改原生项目类型或标签。

- `logo` 返回受保护的本地项目图标地址，无图标时为 `null`。作者和截图目前为空数组。
- `latestFiles` 最多包含最新 50 个已发布文件，`latestFilesIndexes` 使用这些文件的实际版本、通道与加载器；完整列表应查询 `/files` 并分页。
- `gameVersions` 包含保留的 Minecraft 声明和标准大小写加载器名，例如 `["1.21.1","Fabric"]`。
- `hashes` 使用官方 `algo=1` 表示 SHA1。**`algo=2` 是 MD5，不是 SHA512**；本地未保存 MD5，因此不返回该项。原生 API 的 SHA512 仍然保留。
- 未计算的 `fileFingerprint` 为 `0`，`modules`、`dependencies`、`sortableGameVersions` 为空；没有实现指纹匹配、依赖 ID 解析或包内可执行性校验，不能依赖这些默认值进行安装规划。
- 本地下载数映射到 `downloadCount`；`favoriteCount`、`thumbsUpCount`、`gamePopularityRank` 为 `0`，`hasCommentsEnabled=false`、`featuredProjectTag=0`（官方 None 枚举）、`allowModDistribution=null`。许可证取最新可见已发布文件的 metadata，未知为空字符串。
- `status` / `fileStatus` 等默认值只表示本地可用记录，不是上游审核结果或再分发授权。日期使用 UTC RFC3339；本地无上游排名、收藏、评论和评分系统。

### 官方目录快照

游戏、类别、版本类型及 V1/V2 版本组采用官方 API 返回数据的**内嵌快照**，不是伪造的新目录，也不会在每个请求中联网更新。当前快照含 148 个类别、41 个版本类型、38 个版本组（含加载器版本）；新增游戏版本不保证立即出现。目录 ID 属于官方，项目/文件 ID 则属于本实例。

若官方目录变化，`--live` 对照检查会失败，提示维护者重新审阅并更新 `internal/server/curseforge_catalog.json` 后重建；正常运行不依赖官方可用性或官方密钥。快照中不包含密钥、私有项目或用户认证信息。

## 6. 下载、缓存与错误

`downloadUrl` 和 `download-url` 返回本地 `/api/v1/versions/{原生版本ID}/download`，**不是匿名签名链接**。访问该 URL 仍须有项目作用域及 `download` 动作的 Token。鉴权后按工坊的下载优先级选择已有副本：本地文件由 Bucket 自托管下载，GitHub / CNB Releases 返回 `307 Temporary Redirect` 和可信临时签名 `Location`；**不提供云端文件代理回退**。不返回私有仓库裸链接或供应商 Token。图标仍须携带 Bucket 授权。

客户端应关闭自动跨源跳转，读取 `Location` 后新建不含 `x-api-key`、`Apikey`、`Authorization`、Bucket Cookie 或 Referer 的请求。不要假定下载库会移除自定义认证头。验证目标为 HTTPS、无用户信息且是供应商资产域名，下载后核验文件大小与哈希；不要缓存、持久化或记录签名 URL。CNB 的 `share=true` 链接由供应商限制为 12 小时 / 最多 10 次下载，分片与重试需考虑该限额；GitHub 有效期不写死。

签名解析失败可以选择下一个已有副本，全部失败返回 `502`，不会读取云端文件体做代理。跳转发出后的 CDN 失败由客户端处理，可重新向 Bucket 申请。撤销 Bucket 凭据不会立即收回已经发放的供应商链接。云端下载计数仅代表签名跳转发放；能力链接每次访问入口仍会消费次数，包括后续存储失败。

- `/v1`、`/v2` JSON 响应：`Cache-Control: private, no-store`，`CDN-Cache-Control: no-store`。
- 图标使用私有浏览器缓存与 ETag；下载入口（含签名跳转）使用 `private, no-store, no-transform` 和 `Referrer-Policy: no-referrer`。本地文件支持 ETag 和 Range；云端能力取决于 CDN。两者同样禁止公共 CDN 缓存。
- 反向代理、Cloudflared、CDN 不得对这些私有 API 和下载启用公共缓存或绕过鉴权。本应用不安装、启动或管理 Cloudflared。

错误沿用本应用的 `{ "error": "..." }`，**没有宣称与官方所有错误体完全相同**：

| 状态码        | 含义                                                                     |
| ------------- | ------------------------------------------------------------------------ |
| `400`         | 非法分页、参数或批量请求；明确不支持的功能选项                           |
| `401`         | 缺少、无效、过期、撤销或混用认证信息                                     |
| `403`         | 缺少动作、项目作用域或 IP 不允许；仅提供浏览器 Cookie                    |
| `404`         | 不可见/不存在的项目、草稿文件、错误的项目-文件绑定、未实现路径或其他游戏 |
| `405`         | 已实现资源不支持该 HTTP 方法                                             |
| `429`         | Token 速率限制                                                           |
| `500` / `503` | 内部故障或必要后端能力不可用；不降级为绕过权限读取                       |
| `502`         | 下载来源不可用、本地大小不符或无法取得可信签名地址                                       |

指纹、featured 列表、作者接口、完整平台写操作、官方上传协议、其他游戏、上游项目代理和官方响应签名均未实现。写入、创建项目和发布仍使用管理台、原生 API 或[受限 MCP](mcp.md)。

## 7. 完整接入示例

下面是 **PowerShell 5.x** 示例。先将秘密管理器提供的本地 Token 放入进程环境变量 `NSB_API_TOKEN`；不要复制真实 Token 到文档或提交记录。

```powershell
$base = 'https://bucket.example'
if (-not $env:NSB_API_TOKEN) { throw 'NSB_API_TOKEN is required' }
$headers = @{ 'x-api-key' = $env:NSB_API_TOKEN; Accept = 'application/json' }

# Discover the local numeric project ID; do not use an upstream CurseForge ID.
$mods = Invoke-RestMethod -Uri "$base/v1/mods/search?gameId=432&sortField=4&pageSize=10&index=0" -Headers $headers
if ($mods.data.Count -eq 0) { throw 'No accessible projects' }
$modId = $mods.data[0].id

$files = Invoke-RestMethod -Uri "$base/v1/mods/$modId/files?pageSize=10&index=0" -Headers $headers
if ($files.data.Count -eq 0) { throw 'No published files' }
$fileId = $files.data[0].id

$link = Invoke-RestMethod -Uri "$base/v1/mods/$modId/files/$fileId/download-url" -Headers $headers
# Do not forward credentials to a different origin.
$download = [Uri]$link.data
$origin = [Uri]$base
if ($download.GetLeftPart([UriPartial]::Authority) -ne $origin.GetLeftPart([UriPartial]::Authority)) {
    throw 'Unexpected download origin'
}
# Use separate requests: custom API headers must NEVER follow a cloud redirect.
Add-Type -AssemblyName System.Net.Http
$handler = New-Object System.Net.Http.HttpClientHandler
$handler.AllowAutoRedirect = $false
$handler.UseCookies = $false
$client = New-Object System.Net.Http.HttpClient($handler)
$client.Timeout = [TimeSpan]::FromMinutes(30)
$response = $null
$output = $null
try {
    $request = New-Object System.Net.Http.HttpRequestMessage([System.Net.Http.HttpMethod]::Get, $download)
    $request.Headers.Add('x-api-key', $env:NSB_API_TOKEN)
    try {
        $response = $client.SendAsync($request, [System.Net.Http.HttpCompletionOption]::ResponseHeadersRead).GetAwaiter().GetResult()
    } finally { $request.Dispose() }
    if ([int]$response.StatusCode -eq 307) {
        $target = $response.Headers.Location
        $trusted = $target.IsAbsoluteUri -and $target.Scheme -eq 'https' -and $target.UserInfo -eq '' -and $target.IsDefaultPort -and $target.Query -ne '' -and $target.Fragment -eq ''
        $assetHost = $target.DnsSafeHost
        $trusted = $trusted -and ($assetHost -in @('release-assets.githubusercontent.com', 'objects.githubusercontent.com', 'github-releases.githubusercontent.com', 'github-production-release-asset-2e65be.s3.amazonaws.com') -or ($assetHost -match '\.cnb\.cool$' -and $assetHost -ne 'api.cnb.cool') -or $assetHost -match '^[a-z0-9-]+\.cos\.[a-z0-9-]+\.myqcloud\.com$')
        if (-not $trusted) { throw 'Untrusted signed download target' }
        $response.Dispose()
        $response = $null
        # No default headers, API key, Authorization, Cookie or Referer on this request.
        $response = $client.GetAsync($target, [System.Net.Http.HttpCompletionOption]::ResponseHeadersRead).GetAwaiter().GetResult()
    }
    [void]$response.EnsureSuccessStatusCode()
    $output = [IO.File]::Create([IO.Path]::GetFullPath('.\artifact.jar'))
    $response.Content.CopyToAsync($output).GetAwaiter().GetResult()
} finally {
    if ($output) { $output.Dispose() }
    if ($response) { $response.Dispose() }
    $client.Dispose()
    $handler.Dispose()
}
```

Bash / curl 搜索示例（`NSB_API_TOKEN` 同样为本地 Token）：

```sh
BASE='https://bucket.example'
: "${NSB_API_TOKEN:?Provide a local API token through a protected environment}"
curl --fail-with-body --get "$BASE/v1/mods/search" \
  --header "x-api-key: $NSB_API_TOKEN" \
  --header 'Accept: application/json' \
  --data-urlencode 'gameId=432' \
  --data-urlencode 'gameVersions=["1.21.1"]' \
  --data-urlencode 'modLoaderTypes=[4,6]' \
  --data-urlencode 'sortField=4' \
  --data-urlencode 'pageSize=10'
```

客户端须读取实际返回的 `pagination` 和 `id`，不要假定前面示例中的数字 ID、总数或默认字段是业务数据。

## 8. 复现验证与官方参考

先构建真实内嵌产物，再运行独立验收：

```powershell
pnpm build
python -B scripts/smoke/curseforge.py --exe bin/ni-sourcebucket-windows-amd64.exe

# Optional: the current process must have a genuine upstream key, never a local token.
python -B scripts/smoke/curseforge.py --exe bin/ni-sourcebucket-windows-amd64.exe --live
```

`--live` 读取**进程环境**中的 `CURSEFORGE_API_KEY`，通过 `x-api-key` 请求 `https://api.curseforge.com`，比对官方 OpenAPI、真实 Mod / File 字段与类型、游戏/类别/版本目录、排序及加载器行为。它不将官方密钥发给本地服务，不写入 `.env` 或快照；网络、权限或官方目录变更会导致非零退出，不会跳过后声称通过。

本地脚本启动真实可执行文件，创建随机 loopback 端口、隔离数据库和本地文件，通过正常 HTTP 初始化、上传、Token 管理及下载；仅在自己的停止状态测试库中构造草稿。检查授权、已发布隔离、批量/分页、下载字节与 SHA1、缓存策略、未知 API 不落入 SPA、重启 ID 稳定性，并在 `finally` 清理该进程与临时凭据。它不覆盖真实 GitHub 存储或外部隧道云端 E2E。

相关回归测试位于 `internal/server/curseforge*_test.go`、`internal/database/curseforge_test.go`、`cmd/sourcebucket/curseforge_test.go`；正常 `go test -mod=readonly -count=1 ./...` 不需要官方凭据或公网。

官方依据：[REST API 文档](https://docs.curseforge.com/rest-api/) 与 [在线 OpenAPI](https://api.curseforge.com/swagger/v1/swagger.json)。实现同时核对在线契约和实际响应：例如 `featuredProjectTag=0` 表示 None、排序字段 `13` 表示 Relevancy；搜索实测接受 loader-only，名称默认排序为升序。本项目只保证本文列出的已验证子集，不隶属于或得到 CurseForge 官方背书。
