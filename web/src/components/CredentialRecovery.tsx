export function CredentialRecovery() {
  return (
    <details className="credential-recovery">
      <summary>忘记管理员账号或密码？</summary>
      <div>
        <p>
          恢复需要服务器环境配置的管理权限，不通过网页或 API
          接收新密码。停止服务，在实际加载的 .env 或进程环境中设置：
        </p>
        <pre className="copyable">
          <code>
            {
              "NSB_RESET_ADMIN_PASS=<NEW_STRONG_PASSWORD>\n# 可选；留空保留原用户名\nNSB_RESET_ADMIN_USER=<NEW_USERNAME>"
            }
          </code>
        </pre>
        <p>
          NSB_RESET_ADMIN_PASS 必填；NSB_RESET_ADMIN_USER
          可选。重启服务会更新已有管理员凭证，并撤销所有当前登录会话，不会删除项目文件。
        </p>
        <p>
          密码须为 12–72 个 UTF-8
          字节。确认能够登录后，立即删除明文凭证变量并再次重启；不要将真实密码粘贴到聊天、提交到仓库或保留在日志中。
        </p>
      </div>
    </details>
  );
}
