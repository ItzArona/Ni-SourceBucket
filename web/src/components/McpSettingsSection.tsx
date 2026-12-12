import { Link } from "react-router-dom";
import { mcpClientExample, mcpCurlExample } from "../mcpSettings";
import { Disclosure } from "./Disclosure";
import "../compatibility.css";

export function McpSettingsSection({
  enabled = false,
  endpoint,
  onChange,
  disabled = false,
}: {
  enabled: boolean;
  endpoint: string;
  onChange: (enabled: boolean) => void;
  disabled?: boolean;
}) {
  return (
    <section className="mcp-settings" aria-labelledby="mcp-settings-title">
      <div className="mcp-settings-head">
        <div>
          <span className="eyebrow">OPTIONAL / AI PUBLISHING</span>
          <h3 id="mcp-settings-title">MCP 工坊接入</h3>
        </div>
        <span className="tag">默认关闭</span>
      </div>
      <label className="check-row mcp-toggle">
        <input
          name="mcp_enabled"
          type="checkbox"
          role="switch"
          checked={enabled}
          onChange={(event) => onChange(event.target.checked)}
          disabled={disabled}
        />
        <span>
          允许 MCP 客户端接入
          <small>
            {enabled
              ? "保存后启用；仍需有效 API Token 与对应权限，不是匿名入口。"
              : "保持关闭时不会开放 LLM 工具访问。需明确开启并保存后生效。"}
          </small>
        </span>
      </label>
      <p>
        启用后，LLM
        可通过真实接口创建项目、检查档案并发布上传的文件。此操作会写入你的工坊，不是只读聊天；只连接可信客户端，并使用最小权限
        Token。
      </p>
      <div className="field">
        <label>MCP 服务端地址</label>
        <code className="mcp-endpoint copyable">{endpoint}</code>
        <small>
          客户端请求头使用 <code>Apikey</code>
          。此页面只展示占位示例，不读取或回显你的实际 API key。
        </small>
      </div>
      <Disclosure title="客户端配置示例" className="mcp-example">
        <pre className="copyable">
          <code>{mcpClientExample(endpoint)}</code>
        </pre>
      </Disclosure>
      <Disclosure title="HTTP 请求示例" className="mcp-example">
        <pre className="copyable">
          <code>{mcpCurlExample(endpoint)}</code>
        </pre>
      </Disclosure>
      <p>
        同一项目的发布版本号或产物文件名重复会被拒绝。请让 LLM
        迭代发布版本号，并重新命名产物后再上传；仅改版本号不能解决同名文件冲突。同一
        Minecraft 游戏版本可用于多个作品更新。
      </p>
      <small className="muted">
        文件通过 base64 传输，单文件有效上限为 8 MiB
        与服务器上传上限中的较小值；大文件请使用网页上传。创建新项目需要包含「*」的全部项目范围与对应创建权限；仅发布到已有项目时可限制为指定项目。开启
        MCP 不会授予权限，也不会绕过私有工坊、存储方式或 API Key 的 action /
        项目 / IP / 速率限制。
      </small>
      <Link className="text-link" to="/app/tokens">
        查看权限并创建最小权限 API Token →
      </Link>
    </section>
  );
}
