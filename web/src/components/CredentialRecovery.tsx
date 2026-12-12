import { Disclosure } from "./Disclosure";

export function CredentialRecovery() {
  return (
    <Disclosure title="忘记管理员账号或密码？" className="credential-recovery">
      <p className="recovery-intro">
        需要服务器配置权限。网页不接收新密码，也不会删除项目文件。
      </p>
      <ol className="recovery-steps">
        <li>
          <strong>停止服务，编辑实际加载的 .env</strong>
          <p>设置新密码；需要更改登录名时，再填写可选的用户名。</p>
          <div className="recovery-variables">
            <div>
              <code>NSB_RESET_ADMIN_PASS</code>
              <span>新强密码 · 必填</span>
            </div>
            <div>
              <code>NSB_RESET_ADMIN_USER</code>
              <span>新用户名 · 可选，留空保留原名</span>
            </div>
          </div>
        </li>
        <li>
          <strong>重启并使用新凭证登录</strong>
          <p>密码须为 12–72 个 UTF-8 字节。原有登录会话会被撤销。</p>
        </li>
        <li>
          <strong>移除恢复变量，再次重启</strong>
          <p>确认登录成功后，删除明文凭证，避免之后每次启动都重置账号。</p>
        </li>
      </ol>
      <p className="recovery-footnote">
        不要把真实密码粘贴到聊天、提交到仓库或保留在日志中。
      </p>
    </Disclosure>
  );
}
