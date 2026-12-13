# 变更记录

## [v1.0.0](https://github.com/ItzArona/Ni-SourceBucket/releases/tag/v1.0.0)

首个稳定版。单个可执行文件内置管理台，支持 Windows x64、Linux x64 和 macOS Apple Silicon，也可通过 Docker 或 Compose 部署。

- 管理 Minecraft 项目和发布档案，记录游戏版本、加载器及文件兼容性。
- 在本地加密存储、GitHub Releases 和 CNB Releases 间选择存储位置，按需手动或自动同步副本。CNB 使用 Personal Token。
- 按下载优先级选择已有副本。本地支持断点续传，云端通过鉴权后跳转至临时签名地址，不经服务器转发文件内容。
- 提供 API Key、限次签名链接、管理 API 和 CurseForge 只读兼容接口。
