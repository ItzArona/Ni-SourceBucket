import { useState, type FormEvent } from "react";
import {
  CalendarDays,
  KeyRound,
  Plus,
  ShieldCheck,
  Trash2,
} from "lucide-react";
import { ExpiryPicker, formatTokenExpiry } from "../components/ExpiryPicker";
import { api } from "../api";
import type { ApiToken } from "../types";
import { selectedActions, selectedProjects, tokenActions } from "../security";
import {
  CustomSelect,
  date,
  Empty,
  ErrorBox,
  Field,
  Heading,
  Loading,
  Modal,
  Notice,
  Secret,
  split,
  Submit,
  text,
  useLoad,
} from "../ui";

export function Tokens() {
  const state = useLoad(() => api.tokens());
  const projects = useLoad(() => api.projects());
  const [creating, setCreating] = useState(false);
  const [projectScope, setProjectScope] = useState("scoped");
  const [expiresAt, setExpiresAt] = useState(0);
  const [editingExpiry, setEditingExpiry] = useState(false);
  const [created, setCreated] = useState<{
    token: ApiToken;
    secret: string;
  } | null>(null);
  const [revoking, setRevoking] = useState<ApiToken | null>(null);
  const [error, setError] = useState<unknown>(null);
  const [busy, setBusy] = useState(false);
  function openCreation() {
    setProjectScope("scoped");
    setExpiresAt(0);
    setEditingExpiry(false);
    setError(null);
    setCreating(true);
  }
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const form = new FormData(event.currentTarget);
    const actions = selectedActions(form);
    if (!actions.length) {
      setError(new Error("请至少授予一项权限。"));
      return;
    }
    if (expiresAt !== 0 && expiresAt <= Date.now() / 1000) {
      setError(new Error("到期时间必须晚于现在。"));
      return;
    }
    setBusy(true);
    setError(null);
    try {
      const result = await api.createToken({
        name: text(form, "name"),
        actions,
        project_ids: selectedProjects(
          form,
          projects.data?.map((project) => project.id) ?? []
        ),
        ip_allowlist: split(form.get("ip_allowlist")),
        rate_limit: Number(form.get("rate_limit")),
        expires_at: expiresAt,
      });
      setCreating(false);
      setCreated(result);
      state.reload();
    } catch (error) {
      setError(error);
    } finally {
      setBusy(false);
    }
  }
  return (
    <>
      <Heading
        eyebrow="ACCESS / API TOKENS"
        title="有边界的访问，才安心。"
        description="给每个工具独立的 Token，只授予它真正需要的权限。"
        action={
          <button className="button primary" onClick={openCreation}>
            <Plus size={16} />
            创建 Token
          </button>
        }
      />
      <div className="token-layout">
        <div>
          {Boolean(error) && !creating && <ErrorBox error={error} />}
          {state.loading ? (
            <Loading />
          ) : state.error ? (
            <ErrorBox error={state.error} retry={state.reload} />
          ) : !state.data?.length ? (
            <div className="panel">
              <Empty
                title="还没有外部工具接入。"
                action={
                  <button className="button secondary" onClick={openCreation}>
                    <KeyRound size={15} />
                    创建第一枚 Token
                  </button>
                }
              >
                为自动化发布、下载脚本或 CI 创建独立凭证。
              </Empty>
            </div>
          ) : (
            state.data.map((token) => (
              <article className="token-card" key={token.id}>
                <div className="token-card-top">
                  <div>
                    <h3>{token.name}</h3>
                    <code>{token.prefix}••••••••</code>
                  </div>
                  {token.revoked ? (
                    <span className="tag">已撤销</span>
                  ) : (
                    <button
                      className="icon-button"
                      onClick={() => setRevoking(token)}
                      aria-label={`撤销 ${token.name}`}
                    >
                      <Trash2 size={16} />
                    </button>
                  )}
                </div>
                <div className="tag-list">
                  {token.actions?.map((action) => (
                    <span className="tag" key={action}>
                      {action}
                    </span>
                  ))}
                  {token.project_ids?.includes("*") ? (
                    <span className="tag warning">全部项目（明确授权）</span>
                  ) : token.project_ids?.length ? (
                    <span className="tag green">
                      限定 {token.project_ids.length} 个项目
                    </span>
                  ) : (
                    <span className="tag">无项目权限</span>
                  )}
                </div>
                <div className="token-meta">
                  <span>创建于 {date(token.created_at)}</span>
                  <span>
                    {formatTokenExpiry(token.expires_at)}
                    {token.expires_at ? " 到期" : ""}
                  </span>
                  <span>最近使用 {date(token.last_used_at)}</span>
                  <span>{token.rate_limit} 次 / 分钟</span>
                </div>
              </article>
            ))
          )}
        </div>
        <aside className="info-panel">
          <ShieldCheck size={25} strokeWidth={1.2} />
          <h3>
            最小权限，
            <br />
            也可以很从容。
          </h3>
          <p>
            一个用途，一枚 Token。需要自动下载时，不必赋予发布与删除权限。
            <br />
            <br />
            完整密钥仅在创建时显示一次，若遗失请撤销后重新生成。REST API 使用
            Authorization 或 x-api-key 请求头，MCP 仅使用 Apikey 请求头。
          </p>
          <pre>
            {
              "Authorization: Bearer <YOUR_TOKEN>\n\n不要将凭证提交到 Git，\n也不要放进公开的命令日志。"
            }
          </pre>
        </aside>
      </div>
      {creating && (
        <Modal
          title="创建 API Token"
          onClose={() => {
            if (!busy) setCreating(false);
          }}
        >
          <form className="form-stack" onSubmit={submit}>
            <Field label="名称">
              <input
                name="name"
                maxLength={120}
                required
                placeholder="这枚 Token 用在哪里？"
              />
            </Field>
            <fieldset className="permissions">
              <legend>允许的操作</legend>
              {tokenActions.map(([value, label]) => (
                <label className="check-row" key={value}>
                  <input type="checkbox" name="actions" value={value} />
                  <span>
                    {label}
                    <small>{value}</small>
                  </span>
                </label>
              ))}
            </fieldset>
            <Notice>
              如需创建限时分享链接，请同时勾选「创建与撤销链接」与「下载文件」。
            </Notice>
            <Field
              label="项目授权范围"
              hint={
                projectScope === "scoped"
                  ? "未选择项目时，Token 不具备项目访问权限。"
                  : undefined
              }
            >
              <CustomSelect
                name="project_scope"
                ariaLabel="项目授权范围"
                value={projectScope}
                onChange={setProjectScope}
                options={[
                  { value: "scoped", label: "指定项目" },
                  { value: "all", label: "全部项目" },
                ]}
              />
            </Field>
            {projectScope === "all" ? (
              <Notice tone="warning">
                此 Token
                将拥有全部项目（含后续新建项目）的访问权限，请按需开启。
              </Notice>
            ) : projects.loading ? (
              <Loading />
            ) : projects.error ? (
              <ErrorBox error={projects.error} retry={projects.reload} />
            ) : !projects.data?.length ? (
              <Notice>
                暂无可选项目。要通过 MCP
                创建首个项目，请选择「全部项目」并勾选「创建与编辑项目」。
              </Notice>
            ) : (
              <fieldset className="permissions">
                <legend>指定项目</legend>
                {projects.data.map((project) => (
                  <label className="check-row" key={project.id}>
                    <input
                      type="checkbox"
                      name="project_ids"
                      value={project.id}
                    />
                    {project.name}
                  </label>
                ))}
              </fieldset>
            )}
            <Field
              label="允许的 IP / CIDR"
              hint="每行一个或逗号分隔；留空表示不限制来源 IP。"
            >
              <textarea
                name="ip_allowlist"
                rows={2}
                style={{ minHeight: 65 }}
              />
            </Field>
            <div className="form-grid">
              <Field label="每分钟请求上限">
                <input
                  name="rate_limit"
                  type="number"
                  min={1}
                  max={100000}
                  defaultValue={60}
                  required
                />
              </Field>
              <Field label="到期时间（可选）">
                <button
                  type="button"
                  className="custom-select-trigger"
                  aria-haspopup="dialog"
                  aria-expanded={editingExpiry}
                  disabled={busy}
                  onClick={() => setEditingExpiry(true)}
                >
                  {formatTokenExpiry(expiresAt)}
                  <CalendarDays size={16} aria-hidden="true" />
                </button>
              </Field>
            </div>
            <Notice tone="warning">
              建议按最小权限原则配置项目范围、来源 IP 与到期时间。
            </Notice>
            {Boolean(error) && <ErrorBox error={error} />}
            <div className="form-actions">
              <button
                className="button secondary"
                type="button"
                disabled={busy}
                onClick={() => setCreating(false)}
              >
                取消
              </button>
              <Submit busy={busy}>创建 Token</Submit>
            </div>
          </form>
        </Modal>
      )}
      {creating && editingExpiry && (
        <ExpiryPicker
          value={expiresAt}
          onClose={(seconds) => {
            setExpiresAt(seconds);
            setEditingExpiry(false);
          }}
        />
      )}
      {created && (
        <Modal title="Token 已创建" onClose={() => setCreated(null)}>
          {created.secret ? (
            <Secret value={created.secret} />
          ) : (
            <Notice tone="warning">未能获取完整密钥，请稍后重试。</Notice>
          )}
          <Notice>
            关闭此窗口后将无法再次查看完整凭证。请将它保存在密码管理器或安全的环境变量中。
          </Notice>
          <div className="form-actions">
            <button className="button primary" onClick={() => setCreated(null)}>
              我已妥善保存
            </button>
          </div>
        </Modal>
      )}
      {revoking && (
        <Modal
          title="撤销这枚 Token？"
          onClose={() => {
            if (!busy) setRevoking(null);
          }}
        >
          <p>
            「{revoking.name}
            」将立即失去访问权限，使用它的脚本和工具会停止工作。
          </p>
          <div className="form-actions">
            <button
              className="button secondary"
              disabled={busy}
              onClick={() => setRevoking(null)}
            >
              保留
            </button>
            <button
              className="button danger-button"
              disabled={busy}
              onClick={async () => {
                setBusy(true);
                try {
                  await api.revokeToken(revoking.id);
                  setRevoking(null);
                  state.reload();
                } catch (error) {
                  setError(error);
                  setRevoking(null);
                } finally {
                  setBusy(false);
                }
              }}
            >
              {busy ? "正在撤销…" : "确认撤销"}
            </button>
          </div>
        </Modal>
      )}
    </>
  );
}
