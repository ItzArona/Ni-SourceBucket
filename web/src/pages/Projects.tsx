import { useState, type FormEvent } from "react";
import {
  Link,
  useNavigate,
  useParams,
  useSearchParams,
} from "react-router-dom";
import {
  ArrowDownToLine,
  ArrowUpRight,
  Box,
  Download,
  Layers,
  Link2,
  Pencil,
  Plus,
  Search,
  Trash2,
} from "lucide-react";
import { api } from "../api";
import type { Project, ProjectInput, ProjectType, Version } from "../types";
import {
  backendNames,
  bytes,
  comma,
  date,
  Empty,
  ErrorBox,
  expiry,
  Field,
  Heading,
  Loading,
  Modal,
  Notice,
  Secret,
  split,
  Submit,
  text,
  typeNames,
  useLoad,
} from "../ui";

export function ProjectForm({
  project,
  onSaved,
  onClose,
}: {
  project?: Project;
  onSaved: (p: Project) => void;
  onClose: () => void;
}) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const form = new FormData(event.currentTarget);
    const body: ProjectInput = {
      name: text(form, "name"),
      slug: text(form, "slug"),
      summary: text(form, "summary"),
      description: text(form, "description"),
      type: text(form, "type") as ProjectType,
      tags: split(form.get("tags")),
    };
    setBusy(true);
    setError(null);
    try {
      onSaved(
        project
          ? await api.updateProject(project.id, body)
          : await api.createProject(body)
      );
    } catch (error) {
      setError(error);
    } finally {
      setBusy(false);
    }
  }
  return (
    <Modal title={project ? "整理项目资料" : "新建项目档案"} onClose={onClose}>
      <form className="form-stack" onSubmit={submit}>
        <div className="form-grid">
          <Field label="项目名称">
            <input
              name="name"
              required
              maxLength={120}
              defaultValue={project?.name}
              placeholder="给你的作品一个名字"
            />
          </Field>
          <Field label="项目标识" hint="小写字母、数字与连字符，用于识别项目。">
            <input
              name="slug"
              required
              pattern="[a-z0-9]+(?:-[a-z0-9]+)*"
              maxLength={80}
              defaultValue={project?.slug}
              placeholder="my-workshop-project"
            />
          </Field>
        </div>
        <Field label="资源类型">
          <select name="type" defaultValue={project?.type ?? "mod"}>
            {Object.entries(typeNames).map(([value, label]) => (
              <option key={value} value={value}>
                {label}
              </option>
            ))}
          </select>
        </Field>
        <Field label="一句话简介">
          <input
            name="summary"
            maxLength={300}
            defaultValue={project?.summary}
            placeholder="它给世界带来什么？"
          />
        </Field>
        <Field label="项目说明">
          <textarea
            name="description"
            defaultValue={project?.description}
            maxLength={20000}
            placeholder="介绍使用方式、兼容条件，或创作的缘由。"
          />
        </Field>
        <Field label="标签" hint="使用逗号分隔，方便之后查找。">
          <input name="tags" defaultValue={project?.tags?.join(", ")} />
        </Field>
        {Boolean(error) && <ErrorBox error={error} />}
        <div className="form-actions">
          <button
            type="button"
            className="button secondary"
            disabled={busy}
            onClick={onClose}
          >
            取消
          </button>
          <Submit busy={busy}>{project ? "保存资料" : "创建档案"}</Submit>
        </div>
      </form>
    </Modal>
  );
}
export function Projects() {
  const state = useLoad(() => api.projects());
  const [params, setParams] = useSearchParams();
  const [query, setQuery] = useState("");
  const [filter, setFilter] = useState("all");
  const [creating, setCreating] = useState(params.get("new") === "1");
  const navigate = useNavigate();
  const close = () => {
    setCreating(false);
    if (params.has("new")) setParams({}, { replace: true });
  };
  const items =
    state.data?.filter(
      (p) =>
        (filter === "all" || p.type === filter) &&
        `${p.name} ${p.slug} ${p.summary} ${p.tags?.join(" ") ?? ""}`
          .toLocaleLowerCase()
          .includes(query.toLocaleLowerCase())
    ) ?? [];
  return (
    <>
      <Heading
        eyebrow="ARCHIVE / PROJECTS"
        title="项目档案"
        description="每个项目一份档案，每个版本一段来处。"
        action={
          <button className="button primary" onClick={() => setCreating(true)}>
            <Plus size={17} />
            新建项目
          </button>
        }
      />
      <div className="toolbar">
        <div className="search">
          <Search size={16} />
          <input
            aria-label="搜索项目"
            placeholder="搜索名称、标签或标识…"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
          />
        </div>
        <div className="filter-tabs" role="group" aria-label="资源类型筛选">
          {[["all", "全部项目"], ...Object.entries(typeNames)].map(
            ([value, label]) => (
              <button
                key={value}
                className={filter === value ? "active" : ""}
                aria-pressed={filter === value}
                onClick={() => setFilter(value)}
              >
                {label}
              </button>
            )
          )}
        </div>
      </div>
      {state.loading ? (
        <Loading />
      ) : state.error ? (
        <ErrorBox error={state.error} retry={state.reload} />
      ) : items.length === 0 ? (
        <div className="panel">
          <Empty
            title={
              state.data?.length
                ? "暂时没有匹配的档案。"
                : "第一份档案，从这里开始。"
            }
            action={
              state.data?.length ? (
                <button
                  className="button secondary"
                  onClick={() => {
                    setQuery("");
                    setFilter("all");
                  }}
                >
                  清除筛选
                </button>
              ) : (
                <button
                  className="button secondary"
                  onClick={() => setCreating(true)}
                >
                  <Plus size={16} />
                  创建第一个项目
                </button>
              )
            }
          >
            {state.data?.length
              ? "试试其他关键词，或切换资源类型。"
              : "模组、整合包、资源包与光影，都可以拥有自己的版本记录。"}
          </Empty>
        </div>
      ) : (
        <>
          <div className="section-caption">
            <span>共 {items.length} 份档案</span>
            <span className="mono">SORTED BY LAST UPDATE</span>
          </div>
          <div className="project-grid">
            {[...items]
              .sort((a, b) => b.updated_at - a.updated_at)
              .map((project) => (
                <Link
                  key={project.id}
                  className="project-card"
                  to={`/app/projects/${encodeURIComponent(project.id)}`}
                >
                  <div className="project-card-top">
                    <span className={`project-glyph ${project.type}`}>
                      <Box size={24} strokeWidth={1.3} />
                    </span>
                    <span className="tag">
                      {typeNames[project.type] ?? project.type}
                    </span>
                  </div>
                  <h3>{project.name}</h3>
                  <p>{project.summary || "这份档案还没有一句话简介。"}</p>
                  <div className="card-meta">
                    <span>
                      <Layers size={12} />
                      {project.version_count} 个版本
                    </span>
                    <span>
                      {date(project.updated_at)}
                      <ArrowUpRight size={13} />
                    </span>
                  </div>
                </Link>
              ))}
          </div>
        </>
      )}
      {creating && (
        <ProjectForm
          onClose={close}
          onSaved={(p) => {
            close();
            navigate(`/app/projects/${encodeURIComponent(p.id)}`);
          }}
        />
      )}
    </>
  );
}
export function ProjectDetail() {
  const { id = "" } = useParams();
  const state = useLoad(() => api.project(id), [id]);
  const navigate = useNavigate();
  const [editing, setEditing] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [sharing, setSharing] = useState<Version | null>(null);
  if (state.loading) return <Loading />;
  if (state.error || !state.data)
    return <ErrorBox error={state.error} retry={state.reload} />;
  const { project, versions } = state.data;
  return (
    <>
      <Link className="back-link" to="/app/projects">
        ← 返回项目档案
      </Link>
      <div className="detail-hero">
        <span className={`project-glyph ${project.type}`}>
          <Box strokeWidth={1.3} />
        </span>
        <div className="detail-copy">
          <span className="eyebrow">
            {typeNames[project.type] ?? project.type} / {project.slug}
          </span>
          <h1>{project.name}</h1>
          <p>{project.summary || "尚未填写项目简介。"}</p>
          <div className="tag-list">
            {project.tags?.map((tag) => (
              <span className="tag" key={tag}>
                {tag}
              </span>
            ))}
          </div>
        </div>
        <button className="button secondary" onClick={() => setEditing(true)}>
          <Pencil size={14} />
          编辑资料
        </button>
      </div>
      {Boolean(error) && <ErrorBox error={error} />}
      <div className="detail-grid">
        <div>
          <section className="panel">
            <div className="panel-heading">
              <div>
                <span className="eyebrow">VERSION HISTORY</span>
                <h2>
                  版本档案{" "}
                  <span className="muted">/ {versions?.length ?? 0}</span>
                </h2>
              </div>
              <Link
                className="button primary"
                to={`/app/projects/${encodeURIComponent(id)}/publish`}
              >
                <Plus size={15} />
                发布版本
              </Link>
            </div>
            {!versions?.length ? (
              <Empty
                title="还没有发布的版本。"
                action={
                  <Link
                    className="button secondary"
                    to={`/app/projects/${encodeURIComponent(id)}/publish`}
                  >
                    上传第一份文件
                    <ArrowUpRight size={15} />
                  </Link>
                }
              >
                上传文件后，服务端会自动解析元数据。
              </Empty>
            ) : (
              [...versions]
                .sort((a, b) => b.created_at - a.created_at)
                .map((version) => (
                  <article className="version-item" key={version.id}>
                    <div className="version-title">
                      <h3>{version.name || version.version_number}</h3>
                      <span className="tag green">
                        {version.version_number}
                      </span>
                      <span className="tag">{version.channel}</span>
                    </div>
                    <p>{version.changelog || "这个版本没有填写更新说明。"}</p>
                    <div className="tag-list">
                      {version.mc_versions?.map((mc) => (
                        <span className="tag" key={mc}>
                          MC {mc}
                        </span>
                      ))}
                      {version.loaders?.map((loader) => (
                        <span className="tag" key={loader}>
                          {loader}
                        </span>
                      ))}
                    </div>
                    <div className="version-bottom">
                      <div className="version-meta">
                        <span>{date(version.created_at)}</span>
                        <span>{bytes(version.size)}</span>
                        <span>
                          {backendNames[version.backend] ?? version.backend}
                        </span>
                      </div>
                      <div className="version-actions">
                        <button
                          className="button subtle"
                          onClick={() => setSharing(version)}
                        >
                          <Link2 size={13} />
                          分享
                        </button>
                        <a
                          className="button secondary"
                          href={api.downloadUrl(project.id, version.id)}
                          download
                        >
                          <ArrowDownToLine size={13} />
                          下载
                        </a>
                      </div>
                    </div>
                  </article>
                ))
            )}
          </section>
          <section className="panel">
            <div className="panel-heading">
              <h2>关于这份档案</h2>
            </div>
            <div className="panel-body">
              <p className="description">
                {project.description ||
                  "项目说明仍留白。可以在「编辑资料」中补充使用方式与兼容要求。"}
              </p>
            </div>
          </section>
        </div>
        <aside className="detail-sidebar">
          <section className="panel">
            <div className="panel-heading">
              <h2>档案信息</h2>
            </div>
            <dl className="meta-list">
              <div>
                <dt>创建时间</dt>
                <dd>{date(project.created_at)}</dd>
              </div>
              <div>
                <dt>最后整理</dt>
                <dd>{date(project.updated_at)}</dd>
              </div>
              <div>
                <dt>累计下载</dt>
                <dd>
                  <Download size={12} /> {comma(project.downloads)}
                </dd>
              </div>
              <div>
                <dt>项目标识</dt>
                <dd className="hash">{project.id}</dd>
              </div>
            </dl>
          </section>
          <div className="danger-zone">
            <h3>永久删除项目</h3>
            <p>删除前请确认文件与版本记录已备份。此操作不可撤销。</p>
            <button className="button subtle" onClick={() => setDeleting(true)}>
              <Trash2 size={12} />
              删除项目
            </button>
          </div>
        </aside>
      </div>
      {editing && (
        <ProjectForm
          project={project}
          onClose={() => setEditing(false)}
          onSaved={() => {
            setEditing(false);
            state.reload();
          }}
        />
      )}
      {deleting && (
        <Modal
          title="确认永久删除？"
          onClose={() => {
            if (!busy) setDeleting(false);
          }}
        >
          <p>你将删除「{project.name}」及其所有版本记录。</p>
          <Notice tone="warning">
            此操作不可恢复。请先备份需要保留的资源。
          </Notice>
          <div className="form-actions">
            <button
              className="button secondary"
              disabled={busy}
              onClick={() => setDeleting(false)}
            >
              保留项目
            </button>
            <button
              className="button danger-button"
              disabled={busy}
              onClick={async () => {
                setBusy(true);
                try {
                  await api.deleteProject(id);
                  navigate("/app/projects");
                } catch (error) {
                  setError(error);
                  setDeleting(false);
                } finally {
                  setBusy(false);
                }
              }}
            >
              {busy ? "正在删除…" : "确认永久删除"}
            </button>
          </div>
        </Modal>
      )}
      {sharing && (
        <SharePanel
          projectId={project.id}
          version={sharing}
          onClose={() => setSharing(null)}
        />
      )}
    </>
  );
}
function SharePanel({
  projectId,
  version,
  onClose,
}: {
  projectId: string;
  version: Version;
  onClose: () => void;
}) {
  const state = useLoad(() => api.links(version.id), [version.id]);
  const [secret, setSecret] = useState("");
  const [error, setError] = useState<unknown>(null);
  const [busy, setBusy] = useState(false);
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const form = new FormData(event.currentTarget);
    const expires = expiry(text(form, "expires_at"));
    if (expires <= Date.now() / 1000) {
      setError(new Error("到期时间必须晚于现在。"));
      return;
    }
    setBusy(true);
    setError(null);
    setSecret("");
    try {
      const link = await api.createLink(version.id, {
        project_id: projectId,
        expires_at: expires,
        max_uses: Number(form.get("max_uses")),
      });
      if (link.url) setSecret(link.url);
      else
        setError(
          new Error(
            "链接已创建，但服务器没有返回签名 URL。请检查签名链接 API 配置。"
          )
        );
      state.reload();
    } catch (error) {
      setError(error);
    } finally {
      setBusy(false);
    }
  }
  return (
    <Modal
      title={`分享版本 · ${version.version_number}`}
      onClose={() => {
        if (!busy) onClose();
      }}
    >
      <Notice>
        签名链接是一份临时访问凭证。创建它需要 links:write 与 download
        权限。拿到链接的人可在限制范围内下载，请仅分享给可信的人。
      </Notice>
      <form className="form-stack" onSubmit={submit}>
        <div className="form-grid">
          <Field label="到期时间">
            <input name="expires_at" type="datetime-local" required />
          </Field>
          <Field label="最多下载次数">
            <input
              name="max_uses"
              type="number"
              min={1}
              max={100000}
              defaultValue={1}
              required
            />
          </Field>
        </div>
        {Boolean(error) && <ErrorBox error={error} />}
        <Submit busy={busy}>
          创建限时链接
          <Link2 size={15} />
        </Submit>
      </form>
      {secret && <Secret value={secret} label="签名链接 · 请现在复制" />}
      <div className="link-list">
        <span className="eyebrow">EXISTING LINKS</span>
        {state.loading ? (
          <Loading label="正在读取分享记录…" />
        ) : state.error ? (
          <ErrorBox error={state.error} retry={state.reload} />
        ) : !state.data?.length ? (
          <p className="muted" style={{ marginTop: 12, fontSize: 11 }}>
            尚无此版本的分享记录。
          </p>
        ) : (
          state.data.map((link) => (
            <div className="link-item" key={link.id}>
              <div>
                <span>
                  {link.revoked
                    ? "已撤销"
                    : link.expires_at < Date.now() / 1000
                    ? "已到期"
                    : "生效中"}{" "}
                  · {date(link.expires_at)} 到期
                </span>
                <button
                  className="icon-button"
                  aria-label="撤销链接"
                  disabled={busy || link.revoked}
                  onClick={async () => {
                    setBusy(true);
                    try {
                      await api.revokeLink(link.id);
                      state.reload();
                    } catch (error) {
                      setError(error);
                    } finally {
                      setBusy(false);
                    }
                  }}
                >
                  <Trash2 size={14} />
                </button>
              </div>
              <small>
                {link.uses} / {link.max_uses || "不限"} 次使用 · {link.id}
              </small>
            </div>
          ))
        )}
      </div>
    </Modal>
  );
}
