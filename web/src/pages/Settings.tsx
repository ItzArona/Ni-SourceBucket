import { useEffect, useState, type FormEvent } from "react";
import { NavLink, Route, Routes } from "react-router-dom";
import {
  AlertCircle,
  CheckCircle2,
  Cloud,
  GitBranch as Github,
  RefreshCw,
  Settings,
  ShieldCheck,
} from "lucide-react";
import { api } from "../api";
import type { GitHubSettings, RuntimeSettings } from "../types";
import {
  backendNames,
  ErrorBox,
  Field,
  Heading,
  Loading,
  Notice,
  Submit,
  split,
  text,
  useLoad,
} from "../ui";

export function SettingsPage() {
  return (
    <>
      <Heading
        eyebrow="WORKSHOP / SETTINGS"
        title="把工坊，调整到刚刚好。"
        description="配置存储与访问边界。密钥只写入，不在页面回显。"
      />
      <nav className="settings-tabs" aria-label="设置分类">
        <NavLink to="/app/settings" end>
          <Settings size={15} />
          基础设置
        </NavLink>
        <NavLink to="/app/settings/github">
          <Github size={15} />
          GitHub 存储
        </NavLink>
        <NavLink to="/app/settings/cloudflared">
          <Cloud size={15} />
          Cloudflared
        </NavLink>
      </nav>
      <Routes>
        <Route index element={<RuntimeForm />} />
        <Route path="github" element={<GithubForm />} />
        <Route path="cloudflared" element={<RuntimeForm cloud />} />
        <Route
          path="*"
          element={<Notice>没有这个设置分类，请从上方选择。</Notice>}
        />
      </Routes>
    </>
  );
}
function RuntimeForm({ cloud = false }: { cloud?: boolean }) {
  const state = useLoad(() => api.runtime());
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [saved, setSaved] = useState(false);
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!state.data) return;
    const form = new FormData(event.currentTarget);
    const body: RuntimeSettings = cloud
      ? {
          ...state.data,
          trusted_proxies: split(form.get("trusted_proxies")),
          cf_require_tunnel: form.has("cf_require_tunnel"),
          cf_access_require_email: form.has("cf_access_require_email"),
          cf_access_team_domain: text(form, "cf_access_team_domain"),
          cf_access_audience: text(form, "cf_access_audience"),
        }
      : {
          ...state.data,
          public_url: text(form, "public_url"),
          default_storage: text(
            form,
            "default_storage"
          ) as RuntimeSettings["default_storage"],
        };
    setBusy(true);
    setError(null);
    setSaved(false);
    try {
      await api.saveRuntime(body);
      setSaved(true);
    } catch (error) {
      setError(error);
    } finally {
      setBusy(false);
    }
  }
  if (state.loading) return <Loading label="正在读取真实运行时配置…" />;
  if (state.error || !state.data)
    return (
      <>
        <ErrorBox error={state.error} retry={state.reload} />
        <Notice tone="warning">
          设置读取失败。为避免覆盖真实配置，编辑表单暂不显示。
        </Notice>
      </>
    );
  const config = state.data;
  return (
    <>
      <div className="settings-layout">
        <div className="settings-description">
          <h3>{cloud ? "访问边界" : "工坊基础配置"}</h3>
          <p>
            {cloud
              ? "只有可信代理能够提供真实客户端信息。开启强制 Tunnel 前，请先确认反向代理链路与 HTTPS 正常。"
              : "公共地址用于构造服务器签发的分享链接。默认存储决定新版本文件的归档位置。"}
          </p>
        </div>
        <form className="settings-form form-stack" onSubmit={submit}>
          {!cloud ? (
            <>
              <Field
                label="工坊公共地址"
                hint="完整 HTTP(S) 源地址，不含路径、查询参数或账号信息。"
              >
                <input
                  name="public_url"
                  type="url"
                  required
                  defaultValue={config.public_url}
                />
              </Field>
              <Field label="默认存储">
                <select
                  name="default_storage"
                  defaultValue={config.default_storage}
                >
                  {Object.entries(backendNames).map(([key, value]) => (
                    <option value={key} key={key}>
                      {value}
                    </option>
                  ))}
                </select>
              </Field>
            </>
          ) : (
            <>
              <Field
                label="可信代理 CIDR"
                hint="每行一个网段，只信任你实际控制的反向代理。"
              >
                <textarea
                  name="trusted_proxies"
                  defaultValue={config.trusted_proxies?.join("\n")}
                />
              </Field>
              <label className="check-row">
                <input
                  name="cf_require_tunnel"
                  type="checkbox"
                  defaultChecked={config.cf_require_tunnel}
                />
                <span>
                  强制通过 Cloudflare Tunnel 访问
                  <small>配置错误可能阻断管理入口，请保留本地恢复途径。</small>
                </span>
              </label>
              <label className="check-row">
                <input
                  name="cf_access_require_email"
                  type="checkbox"
                  defaultChecked={config.cf_access_require_email}
                />
                <span>
                  要求已验证的 Cloudflare Access 邮箱
                  <small>同时需要有效的 Access 团队域名和 Audience。</small>
                </span>
              </label>
              <Field label="Access 团队域名">
                <input
                  name="cf_access_team_domain"
                  type="url"
                  defaultValue={config.cf_access_team_domain}
                  placeholder="https://你的团队.cloudflareaccess.com"
                />
              </Field>
              <Field label="Access Audience">
                <input
                  name="cf_access_audience"
                  defaultValue={config.cf_access_audience}
                />
              </Field>
            </>
          )}
          {Boolean(error) && <ErrorBox error={error} />}
          {saved && <Notice tone="success">设置已由服务器保存。</Notice>}
          <div className="form-actions">
            <Submit busy={busy} />
          </div>
        </form>
      </div>
      {cloud && <DiagnosticsPanel />}
    </>
  );
}
function GithubForm() {
  const state = useLoad(() => api.github());
  const [mode, setMode] = useState<GitHubSettings["auth_mode"]>("none");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [saved, setSaved] = useState(false);
  useEffect(() => {
    if (state.data) setMode(state.data.auth_mode);
  }, [state.data]);
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!state.data) return;
    const element = event.currentTarget;
    const form = new FormData(element);
    const body: GitHubSettings & { token?: string; private_key?: string } = {
      ...state.data,
      auth_mode: mode,
      repo: text(form, "repo"),
      branch: text(form, "branch"),
      app_id: mode === "app" ? text(form, "app_id") : state.data.app_id,
      installation_id:
        mode === "app"
          ? text(form, "installation_id")
          : state.data.installation_id,
    };
    const token = text(form, "token");
    const privateKey = text(form, "private_key");
    if (token) body.token = token;
    if (privateKey) body.private_key = privateKey;
    setBusy(true);
    setError(null);
    setSaved(false);
    try {
      await api.saveGithub(body);
      const fields = element.querySelectorAll<
        HTMLInputElement | HTMLTextAreaElement
      >("[data-secret]");
      fields.forEach((input) => {
        input.value = "";
      });
      setSaved(true);
    } catch (error) {
      setError(error);
    } finally {
      setBusy(false);
    }
  }
  if (state.loading) return <Loading label="正在读取 GitHub 配置…" />;
  if (state.error || !state.data)
    return (
      <>
        <ErrorBox error={state.error} retry={state.reload} />
        <Notice tone="warning">
          无法读取配置，不会用空白值覆盖现有密钥。请重试或检查管理员权限。
        </Notice>
      </>
    );
  const config = state.data;
  return (
    <div className="settings-layout">
      <div className="settings-description">
        <h3>GitHub 存储连接</h3>
        <p>
          使用自己的仓库归档文件。PAT 适合个人工坊；GitHub App
          提供更独立、可控的授权边界。
          <br />
          <br />
          已保存凭证不回显。留空表示保留当前密钥，不表示删除。
        </p>
      </div>
      <form className="settings-form form-stack" onSubmit={submit}>
        <fieldset className="radio-cards">
          <legend>认证方式</legend>
          {[
            ["none", "未启用"],
            ["pat", "Personal Token"],
            ["app", "GitHub App"],
          ].map(([value, label]) => (
            <label className="radio-card" key={value}>
              <input
                type="radio"
                name="auth_mode"
                value={value}
                checked={mode === value}
                onChange={() => {
                  setMode(value as GitHubSettings["auth_mode"]);
                  setSaved(false);
                }}
              />
              {label}
            </label>
          ))}
        </fieldset>
        {mode !== "none" && (
          <>
            <div className="form-grid">
              <Field label="目标仓库" hint="仓库所有者 / 仓库名。">
                <input
                  name="repo"
                  defaultValue={config.repo}
                  required
                  placeholder="owner/repository"
                />
              </Field>
              <Field label="分支">
                <input name="branch" defaultValue={config.branch} required />
              </Field>
            </div>
            {mode === "pat" ? (
              <Field
                label="Personal Access Token"
                hint={
                  config.token_configured
                    ? "服务端已保存凭证。仅在需要替换时输入新 Token。"
                    : "尚未保存凭证。请提供具备目标仓库所需权限的 Token。"
                }
              >
                <input
                  data-secret
                  name="token"
                  type="password"
                  autoComplete="off"
                  required={!config.token_configured}
                />
              </Field>
            ) : (
              <>
                <div className="form-grid">
                  <Field label="App ID">
                    <input
                      name="app_id"
                      defaultValue={config.app_id}
                      required
                      inputMode="numeric"
                    />
                  </Field>
                  <Field label="Installation ID">
                    <input
                      name="installation_id"
                      defaultValue={config.installation_id}
                      required
                      inputMode="numeric"
                    />
                  </Field>
                </div>
                <Field
                  label="App 私钥（PEM）"
                  hint={
                    config.private_key_configured
                      ? "已保存私钥。留空保留现有值；替换时粘贴完整 PEM。"
                      : "粘贴完整私钥，提交后会清空页面中的输入。"
                  }
                >
                  <textarea
                    data-secret
                    name="private_key"
                    autoComplete="off"
                    spellCheck={false}
                    required={!config.private_key_configured}
                    className="hash"
                  />
                </Field>
              </>
            )}
          </>
        )}
        <Notice>
          <ShieldCheck size={14} /> 认证凭证仅通过同源 API
          发送，不保存到浏览器。启用 GitHub 存储前，请确认仓库与权限正确。
        </Notice>
        {Boolean(error) && <ErrorBox error={error} />}
        {saved && <Notice tone="success">GitHub 设置已由服务器保存。</Notice>}
        <div className="form-actions">
          <Submit busy={busy} />
        </div>
      </form>
    </div>
  );
}
function DiagnosticsPanel() {
  const state = useLoad(() => api.diagnostics());
  return (
    <section className="status-card">
      <div className="panel-heading" style={{ padding: "0 0 17px" }}>
        <h3>
          <Cloud size={18} />
          Cloudflared 诊断
        </h3>
        <button
          className="button subtle"
          onClick={state.reload}
          disabled={state.loading}
        >
          <RefreshCw size={13} />
          重新检查
        </button>
      </div>
      <p style={{ marginTop: 16 }}>
        仅展示服务端能够实际验证的检查结果，不代表浏览器直接探测到 Tunnel 进程。
      </p>
      {state.loading ? (
        <Loading label="正在读取诊断…" />
      ) : state.error ? (
        <>
          <ErrorBox error={state.error} retry={state.reload} />
          <Notice tone="warning">
            诊断接口未返回有效结果，不能据此判断 Tunnel 是否健康。
          </Notice>
        </>
      ) : !state.data?.checks?.length ? (
        <Notice>服务器尚未提供具体诊断项。</Notice>
      ) : (
        state.data.checks.map((check, index) => (
          <div className={`diagnostic-row ${check.status}`} key={index}>
            {check.status === "ok" ? (
              <CheckCircle2 size={17} />
            ) : (
              <AlertCircle size={17} />
            )}
            <div>
              <h4>{check.name}</h4>
              <p>{check.message}</p>
            </div>
          </div>
        ))
      )}
    </section>
  );
}
