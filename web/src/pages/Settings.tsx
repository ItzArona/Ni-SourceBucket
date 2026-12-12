import { useEffect, useState, type FormEvent } from "react";
import { NavLink, Route, Routes } from "react-router-dom";
import {
  Cloud,
  GitBranch as Github,
  Lock,
  Settings,
  ShieldCheck,
} from "lucide-react";
import { api } from "../api";
import { AdminProfileSettings } from "../components/AdminProfileSettings";
import { McpSettingsForm } from "../components/McpSettingsForm";
import { CnbSettingsForm } from "../components/CnbSettingsForm";
import { availableSyncPolicies, storageSource } from "../storage";
import type { AutoSync, StorageOptions } from "../types";
import type { GitHubSettings, RuntimeSettings } from "../types";
import {
  backendNames,
  CustomSelect,
  ErrorBox,
  Field,
  Heading,
  Loading,
  Notice,
  Submit,
  text,
  useLoad,
} from "../ui";

const storageGuides: Array<{
  key: RuntimeSettings["default_storage"];
  name: string;
  privacy: string;
  tone: "high" | "medium";
  limitation: string;
}> = [
  {
    key: "local",
    name: "本地加密存储",
    privacy: "隐私最高 · 仅本机留存",
    tone: "high",
    limitation:
      "受服务器本地磁盘容量与出口带宽限制，无跨节点自动冗余，需自行定期备份数据目录与数据库。",
  },
  {
    key: "github_release",
    name: "GitHub Release",
    privacy: "隐私高 · 仅私有仓库访问",
    tone: "high",
    limitation:
      "依赖已初始化的私有可写仓库；单文件受应用上传上限及 GitHub Release 服务与 API 速率限制。",
  },
  {
    key: "github_contents",
    name: "GitHub Contents",
    privacy: "隐私高 · 仅私有仓库访问",
    tone: "high",
    limitation:
      "单对象上限 10 MiB，不适合大型整合包；频繁写入会持续增加仓库 Git 历史体积。",
  },
  {
    key: "github_gist",
    name: "GitHub Gist",
    privacy: "隐私中 · 未公开列表 + AES-256-GCM 加密",
    tone: "medium",
    limitation:
      "Secret Gist 仅未公开列表而非严格私有；加密前单文件上限 512 KiB，仅支持具 Gist 权限的 PAT（不支持 GitHub App），丢失主密钥将无法解密。",
  },
  {
    key: "cnb_repo",
    name: "CNB Repo",
    privacy: "隐私高 · 仅私有仓库访问",
    tone: "high",
    limitation:
      "单文件最多 10 MiB，使用独立 nsb/UUID 分支保存，不改动主分支；受 CNB 仓库容量与 API 配额限制。",
  },
  {
    key: "cnb_release",
    name: "CNB Releases",
    privacy: "隐私高 · 私有发布附件",
    tone: "high",
    limitation:
      "适合大型文件；目标分支须已初始化，仅支持 Personal Token，受 CNB 服务配额与应用上传上限限制。",
  },
];

const githubAuthGuides: Array<{
  name: string;
  badge: string;
  limitation: string;
}> = [
  {
    name: "Personal Access Token (PAT)",
    badge: "适合个人工坊",
    limitation:
      "绑定个人 GitHub 账号，换号或吊销需重新签发；Fine-grained PAT 存在有效期需定期轮换；仅授仓库 Contents 权限时无法写入 Gist（需额外开启 Gist 权限），且共享个人 API 速率配额。",
  },
  {
    name: "GitHub App",
    badge: "独立授权边界",
    limitation:
      "安装令牌不支持 GitHub Gist 存储后端；配置流程相对复杂（需提供 App ID、Installation ID 与至少 2048 位未加密 RSA PEM 私钥）；仅能访问已显式安装授权的私有仓库。",
  },
];

export function SettingsPage() {
  return (
    <>
      <Heading
        eyebrow="WORKSHOP / SETTINGS"
        title="把工坊，调整到刚刚好。"
        description="管理工坊地址、存储连接、下载优先级与自动同步策略。"
      />
      <nav className="settings-tabs" aria-label="设置分类">
        <NavLink to="/app/settings/profile">
          <ShieldCheck size={15} />
          管理员资料
        </NavLink>
        <NavLink to="/app/settings/mcp">
          <Settings size={15} />
          MCP 接入
        </NavLink>
        <NavLink to="/app/settings" end>
          <Settings size={15} />
          基础设置
        </NavLink>
        <NavLink to="/app/settings/github">
          <Github size={15} />
          GitHub 存储
        </NavLink>
        <NavLink to="/app/settings/cnb">
          <Cloud size={15} />
          CNB 存储
        </NavLink>
      </nav>
      <Routes>
        <Route index element={<RuntimeForm />} />
        <Route path="profile" element={<AdminProfileSettings />} />
        <Route path="mcp" element={<McpSettingsForm />} />
        <Route path="github" element={<GithubForm />} />
        <Route path="cnb" element={<CnbSettingsForm />} />
        <Route
          path="*"
          element={<Notice>没有这个设置分类，请从上方选择。</Notice>}
        />
      </Routes>
    </>
  );
}
function RuntimeForm() {
  const state = useLoad(async () => {
    const [config, storage] = await Promise.all([
      api.runtime(),
      api.storageOptions(),
    ]);
    return { config, storage };
  });
  if (state.loading) return <Loading label="正在读取配置…" />;
  if (state.error || !state.data)
    return <ErrorBox error={state.error} retry={state.reload} />;
  return (
    <RuntimeEditor config={state.data.config} storage={state.data.storage} />
  );
}

function RuntimeEditor({
  config,
  storage,
}: {
  config: RuntimeSettings;
  storage: StorageOptions;
}) {
  const [primary, setPrimary] = useState(storage.default_storage);
  const [sync, setSync] = useState<AutoSync>(config.auto_sync || "off");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [saved, setSaved] = useState(false);
  const storageOptions = storage.backends.map((value) => ({
    value,
    label: backendNames[value] ?? value,
  }));
  const policies = availableSyncPolicies(primary, storage.backends);
  const selectedSync = policies.some((item) => item.value === sync)
    ? sync
    : "off";
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const form = new FormData(event.currentTarget);
    setBusy(true);
    setError(null);
    setSaved(false);
    try {
      const latest = await api.runtime();
      await api.saveRuntime({
        ...latest,
        public_url: text(form, "public_url"),
        default_storage: primary,
        download_priority: text(
          form,
          "download_priority"
        ) as RuntimeSettings["download_priority"],
        auto_sync: selectedSync,
      });
      setSaved(true);
    } catch (failure) {
      setError(failure);
    } finally {
      setBusy(false);
    }
  }
  return (
    <div className="settings-layout">
      <div className="settings-description">
        <h3>工坊基础配置</h3>
        <p>
          默认存储决定新文件的主归档位置。下载优先级独立控制客户端取流来源；自动同步为其他可用来源保留副本，不重复同步到主来源。
        </p>
        <div className="mode-guide-list">
          {storageGuides.map((item) => (
            <div className="mode-guide-item" key={item.key}>
              <div className="mode-guide-head">
                <strong>{item.name}</strong>
                <span className={`privacy-badge ${item.tone}`}>
                  <Lock size={10} />
                  {item.privacy}
                </span>
              </div>
              <div className="mode-guide-body">
                <strong>局限性：</strong>
                {item.limitation}
              </div>
            </div>
          ))}
        </div>
      </div>
      <form className="settings-form form-stack" onSubmit={submit}>
        <Field
          label="工坊公共地址"
          hint="完整 HTTP(S) 源地址，不含路径、查询参数或账号信息。"
        >
          <input
            name="public_url"
            type="url"
            required
            defaultValue={config.public_url}
            disabled={busy}
          />
        </Field>
        <Field
          label="默认存储"
          hint="仅显示已连接的存储；未连接云端时使用本地加密存储。"
        >
          <CustomSelect
            name="default_storage"
            value={primary}
            options={storageOptions}
            disabled={busy}
            ariaLabel="默认存储"
            onChange={(value) => {
              const next = value as RuntimeSettings["default_storage"];
              setPrimary(next);
              setSaved(false);
              if (sync === storageSource(next)) setSync("off");
            }}
          />
        </Field>
        <Field
          label="速率设置"
          hint="优先尝试所选来源的已同步副本，不可用时自动回退。私有文件始终由 Bucket 鉴权取流。"
        >
          <CustomSelect
            name="download_priority"
            defaultValue={config.download_priority || "local"}
            disabled={busy}
            ariaLabel="速率设置"
            options={[
              { value: "cnb", label: "优先从 CNB 源获取" },
              { value: "github", label: "优先从 GitHub 源获取" },
              { value: "local", label: "优先从本地获取" },
            ]}
          />
        </Field>
        <Field
          label="自动同步"
          hint="应用于新发布文件；所有可用源 / 云端源会自动排除主来源，每个云端优先使用 Releases 保留一份副本。已有版本可使用「同步文件」。"
        >
          <CustomSelect
            name="auto_sync"
            value={selectedSync}
            options={policies}
            onChange={(value) => {
              setSync(value as AutoSync);
              setSaved(false);
            }}
            disabled={busy}
            ariaLabel="自动同步"
          />
        </Field>
        <Notice icon={<ShieldCheck size={18} />}>
          Personal Token 仅在服务端使用，客户端得到的是 Bucket
          的受保护下载地址，不是私有仓库裸链接。
        </Notice>
        {!!error && <ErrorBox error={error} />}
        {saved && <Notice tone="success">设置已保存。</Notice>}
        <div className="form-actions">
          <Submit busy={busy} />
        </div>
      </form>
    </div>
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
        <Notice tone="warning">无法读取 GitHub 配置，请稍后重试。</Notice>
      </>
    );
  const config = state.data;
  return (
    <div className="settings-layout">
      <div className="settings-description">
        <h3>GitHub 存储连接</h3>
        <p>
          使用自己的私有仓库归档文件。已保存的凭证不会在页面显示，留空将保持现有配置不变。
        </p>
        <div className="mode-guide-list">
          {githubAuthGuides.map((item) => (
            <div className="mode-guide-item" key={item.name}>
              <div className="mode-guide-head">
                <strong>{item.name}</strong>
                <span className="privacy-badge">{item.badge}</span>
              </div>
              <div className="mode-guide-body">
                <strong>局限性：</strong>
                {item.limitation}
              </div>
            </div>
          ))}
        </div>
      </div>
      <form className="settings-form form-stack" onSubmit={submit}>
        <fieldset className="radio-cards select-none">
          <legend className="select-none">认证方式</legend>
          <div className="radio-card-options">
            {[
              ["none", "未启用"],
              ["pat", "Personal Token"],
              ["app", "GitHub App"],
            ].map(([value, label]) => (
              <label className="radio-card select-none" key={value}>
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
                <span>{label}</span>
              </label>
            ))}
          </div>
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
                    ? "已保存 Token，如需更换请输入新值。"
                    : "请输入具备目标仓库读写权限的 Token。"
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
                      ? "已保存私钥，留空保持不变，如需更换请粘贴新的 PEM 内容。"
                      : "粘贴完整的 PEM 私钥内容。"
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
        <Notice icon={<ShieldCheck size={18} />}>
          启用 GitHub 存储前，请确认目标私有仓库与授权权限已配置正确。
        </Notice>
        {Boolean(error) && <ErrorBox error={error} />}
        {saved && <Notice tone="success">GitHub 设置已保存。</Notice>}
        <div className="form-actions">
          <Submit busy={busy} />
        </div>
      </form>
    </div>
  );
}
