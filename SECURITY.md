# 安全策略

如果问题可能让未获授权的人访问文件、修改设置、取得凭据或影响其他实例，**请勿在公开 Issue 或 PR 中披露细节**。请使用 [GitHub 私密安全报告](https://github.com/ItzArona/Ni-SourceBucket/security/advisories/new)。不确定时也可以先私下报告。

## 受支持的版本

安全修复面向[最新稳定版](https://github.com/ItzArona/Ni-SourceBucket/releases/latest)，通过后续补丁版本交付。旧版本不单独维护。在 `main` 上发现的问题也欢迎报告，请注明提交号。

## 报告内容

- 版本或提交号、操作系统、部署方式，以及是否使用反向代理、GitHub Releases 或 CNB Releases。
- 预期的访问限制、实际结果、受影响的用户或数据范围，以及在自有测试环境中观察到该现象的条件。
- 如有必要，附上使用虚构数据的最小示例和脱敏后的状态码、日志片段。请只在自己拥有或获准使用的实例上验证。

即使是私密报告也不要附上真实密码、初始化 Token、API Key、PAT、App 私钥、Cookie、完整签名链接、`.env`、`.vault_keys`、数据库或数据卷。截图、请求头、重定向的 `Location` 和代理日志也可能包含凭据。若已泄露，请先撤销或轮换受影响的凭据；仅删除帖子并不能使凭据失效。

维护者会通过私密报告跟进、确认影响范围并协调修复与披露时间。修复发布前请勿公开敏感细节。普通故障和使用建议请走 [Issues](https://github.com/ItzArona/Ni-SourceBucket/issues/new/choose)。

## 部署与升级

- 在可信网络中完成首次初始化；对外服务使用 HTTPS，限制管理入口和受信代理范围。只给存储凭据授予目标仓库所需权限。
- 云端临时签名地址在有效期内相当于凭据。客户端跳转到外部资源时不得转发 Bucket 的认证头或 Cookie，见[下载契约](docs/API.md#6-下载缓存与错误)。
- 升级前一致地备份数据库、本地文件和密钥，限制备份访问权限。密钥丢失可能导致已加密数据无法恢复。下载二进制时对照同一版本的 `SHA256SUM.txt` 核验压缩包，详情见[部署文档](docs/deployment.md)。
