export function CredentialRecovery() {
  return (
    <div className="credential-recovery">
      <p className="recovery-intro">重置密码首先需要服务器控制能力</p>
      <ol className="recovery-steps">
        <li>
          <strong>停止服务，设置恢复变量</strong>
          <p>编辑实际加载的 .env 或进程环境，进程环境变量优先</p>
          <div className="recovery-variables">
            <div>
              <code>NSB_RESET_ADMIN_PASS</code>
              <span>新密码 · 必填，12–72 个 UTF-8 字节</span>
            </div>
            <div>
              <code>NSB_RESET_ADMIN_USER</code>
              <span>新用户名 · 可选，留空保留原名</span>
            </div>
          </div>
        </li>
        <li>
          <strong>重启服务，用新密码登录</strong>
        </li>
        <li>
          <strong>确认登录成功，移除恢复变量并再次重启</strong>
        </li>
      </ol>
    </div>
  );
}
