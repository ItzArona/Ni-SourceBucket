import { useEffect, useState, type FormEvent } from "react";
import { loadWorkshopRuntime, mcpEndpoint, saveWorkshopRuntime } from "../mcpSettings";
import { ErrorBox, Loading, Notice, Submit, useLoad } from "../ui";
import { McpSettingsSection } from "./McpSettingsSection";

export function McpSettingsForm() {
  const state = useLoad(loadWorkshopRuntime);
  const [enabled, setEnabled] = useState(false);
  const [busy, setBusy] = useState(false);
  const [saved, setSaved] = useState(false);
  const [error, setError] = useState<unknown>(null);
  useEffect(() => { if (state.data) setEnabled(state.data.mcp_enabled); }, [state.data]);
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!state.data || busy) return;
    setBusy(true);
    setError(null);
    setSaved(false);
    try {
      // Read a fresh full object so toggling MCP cannot roll back unrelated settings.
      const runtime = await loadWorkshopRuntime();
      await saveWorkshopRuntime({ ...runtime, mcp_enabled: enabled });
      setSaved(true);
    } catch (error) {
      setError(error);
    } finally {
      setBusy(false);
    }
  }
  if (state.loading) return <Loading label="正在读取 MCP 配置…" />;
  if (state.error || !state.data) return <ErrorBox error={state.error} retry={state.reload} />;
  return <form className="form-stack" onSubmit={submit}>
    <McpSettingsSection enabled={enabled} endpoint={mcpEndpoint(state.data.public_url)} onChange={(value) => { setEnabled(value); setSaved(false); }} disabled={busy} />
    {Boolean(error) && <ErrorBox error={error} />}
    {saved && <Notice tone="success">MCP 设置已保存。{enabled ? "仅持有有效 Apikey 且具备相应权限的客户端可以接入。" : "服务端已关闭 MCP 接入。"}</Notice>}
    <div className="form-actions"><Submit busy={busy}>保存 MCP 设置</Submit></div>
  </form>;
}
