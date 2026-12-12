import { useState, type FormEvent } from "react";
import { ShieldCheck } from "lucide-react";
import { api } from "../api";
import type { CNBSettings } from "../types";
import { ErrorBox, Field, Loading, Notice, Submit, text, useLoad } from "../ui";

export function CnbSettingsForm() {
  const state = useLoad(() => api.cnb());
  const [saved, setSaved] = useState(false);
  if (state.loading) return <Loading label="正在读取 CNB 配置…" />;
  if (state.error || !state.data)
    return <ErrorBox error={state.error} retry={state.reload} />;
  return (
    <>
      {saved && <Notice tone="success">CNB 设置已保存。</Notice>}
      <CnbForm
        key={JSON.stringify(state.data)}
        config={state.data}
        onSaved={() => {
          setSaved(true);
          state.reload();
        }}
      />
    </>
  );
}

function CnbForm({
  config,
  onSaved,
}: {
  config: CNBSettings;
  onSaved: () => void;
}) {
  const [mode, setMode] = useState(config.auth_mode);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [message, setMessage] = useState("");
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const element = event.currentTarget;
    const form = new FormData(element);
    const body: CNBSettings & { token?: string } = {
      ...config,
      auth_mode: mode,
      repo: text(form, "repo"),
      branch: text(form, "branch"),
    };
    const token = text(form, "token");
    if (token) body.token = token;
    setBusy(true);
    setError(null);
    setMessage("");
    try {
      await api.saveCnb(body);
      const input = element.querySelector<HTMLInputElement>("[data-secret]");
      if (input) input.value = "";
      onSaved();
    } catch (failure) {
      setError(failure);
    } finally {
      setBusy(false);
    }
  }
  return (
    <div className="settings-layout">
      <div className="settings-description">
        <h3>CNB 存储连接</h3>
        <p>
          使用 CNB 私有仓库或 Releases 归档文件，仅支持 Personal
          Token。凭据加密保存，留空保持原值；关闭连接会清除凭据，但不删除已有云端文件。
        </p>
        <div className="mode-guide-list">
          <div className="mode-guide-item">
            <div className="mode-guide-head">
              <strong>CNB Repo</strong>
              <span className="privacy-badge high">私有仓库</span>
            </div>
            <div className="mode-guide-body">
              单文件最多 10 MiB，使用独立 nsb/UUID
              分支保存，不修改主分支；大型文件请使用 Releases。
            </div>
          </div>
          <div className="mode-guide-item">
            <div className="mode-guide-head">
              <strong>CNB Releases</strong>
              <span className="privacy-badge high">私有发布附件</span>
            </div>
            <div className="mode-guide-body">
              适合整合包与大型产物。目标分支须已初始化，文件使用永久保留策略，受
              CNB 服务配额限制。
            </div>
          </div>
        </div>
        <p>
          Personal Token 需授权目标仓库，并授予
          repo-basic-info:r、repo-code:rw、repo-release:rw。请在 CNB 中预先创建
          Private 仓库。
        </p>
      </div>
      <form className="settings-form form-stack" onSubmit={submit}>
        <fieldset className="radio-cards select-none" disabled={busy}>
          <legend>认证方式</legend>
          <div className="radio-card-options">
            {(
              [
                ["none", "未启用"],
                ["pat", "Personal Token"],
              ] as const
            ).map(([value, label]) => (
              <label className="radio-card" key={value}>
                <input
                  type="radio"
                  name="auth_mode"
                  value={value}
                  checked={mode === value}
                  onChange={() => setMode(value)}
                />
                <span>{label}</span>
              </label>
            ))}
          </div>
        </fieldset>
        {mode === "pat" && (
          <>
            <Field
              label="目标私有仓库"
              hint="填写 CNB 完整仓库路径，支持多级组织；不是仓库网址。"
            >
              <input
                name="repo"
                defaultValue={config.repo}
                placeholder="organization/repository"
                required
                disabled={busy}
              />
            </Field>
            <Field
              label="Releases 目标分支"
              hint="须已初始化；Repo 文件使用隔离分支保存。"
            >
              <input
                name="branch"
                defaultValue={config.branch || "main"}
                required
                disabled={busy}
              />
            </Field>
            <Field
              label="Personal Token"
              hint={
                config.token_configured
                  ? "Token 已保存，留空保持不变"
                  : "仅在服务端使用，不下发给下载客户端"
              }
            >
              <input
                data-secret
                name="token"
                type="password"
                autoComplete="off"
                required={!config.token_configured}
                disabled={busy}
              />
            </Field>
          </>
        )}
        <Notice icon={<ShieldCheck size={18} />}>
          只允许私有可写仓库。Bucket 在服务端完成鉴权下载，不向客户端暴露 Token
          或仓库裸链接。
        </Notice>
        {!!error && <ErrorBox error={error} />}
        {message && <Notice tone="success">{message}</Notice>}
        <div className="form-actions">
          <Submit busy={busy} />
          {config.auth_mode === "pat" && (
            <button
              type="button"
              className="button secondary"
              disabled={busy}
              onClick={async () => {
                setBusy(true);
                setError(null);
                setMessage("");
                try {
                  const result = await api.testCnb();
                  setMessage(`已连接私有仓库 ${result.repository.full_name}`);
                } catch (failure) {
                  setError(failure);
                } finally {
                  setBusy(false);
                }
              }}
            >
              测试已保存的连接
            </button>
          )}
        </div>
      </form>
    </div>
  );
}
