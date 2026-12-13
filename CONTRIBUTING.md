# 参与 Ni-SourceBucket

普通问题和建议请先搜索[已有 Issue](https://github.com/ItzArona/Ni-SourceBucket/issues)，再选择[故障、功能或文档表单](https://github.com/ItzArona/Ni-SourceBucket/issues/new/choose)。涉及越权、凭据泄露等安全问题时，请按[安全策略](SECURITY.md)私下报告。

## 开发和验证

从最新 `main` 创建短期分支。环境要求与平台差异见[开发文档](docs/development.md)。从仓库根目录执行：

```sh
pnpm install --frozen-lockfile
pnpm dev
```

提交前停止开发服务器，使用隔离的测试数据。常用检查如下：

```sh
pnpm run typecheck
pnpm run test:web
pnpm run build
pnpm run check:dist
go mod verify
go vet -mod=readonly ./...
go test -mod=readonly -count=1 ./...
```

`pnpm run build` 将管理台嵌入 Go 程序。请保留 `web/dist/.keep`，不要提交构建结果、真实凭据、日志或数据目录。前端依赖有变更时一并更新 `pnpm-lock.yaml`。

## 提交 PR

- 每个 PR 解决一个问题，说明动机、影响范围和验证结果。修复缺陷时附回归测试；界面改动请附脱敏的桌面和移动端截图。
- 改动下载、鉴权或存储行为时覆盖失败路径。使用受控测试服务，不要求贡献者提供真实云端密钥。接口或部署方式变化时同步更新文档。
- 以 `main` 为目标提交 PR，保持分支与主分支同步。合并需要 CI 通过，且至少一位有审阅权限的其他贡献者批准。推送新改动后需要重新审阅。

## 维护者发布

通过 PR 同步根目录和 `web` 下的 `package.json` 版本，更新[变更记录](CHANGELOG.md)。待 `main` 对应提交 CI 通过后，由仓库管理员为该提交创建 `v主版本.次版本.补丁版本` 标签并单独推送。发布流程会校验标签、构建三平台程序，并在压缩包和 `SHA256SUM.txt` 齐备后公开 Release。已推送的版本标签不移动、不删除；需要修正时递增版本号。
