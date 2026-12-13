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
  Download,
  Layers,
  Link2,
  Pencil,
  Plus,
  Search,
  RefreshCw,
  Trash2,
} from "lucide-react";
import { api } from "../api";
import type { Project, ProjectInput, ProjectType, Version } from "../types";
import {
  aggregateCompatibility,
  matchesCompatibility,
  parseCompatibilityList,
} from "../compatibility";
import { useSession } from "../App";
import type { ArchiveInspection } from "../archive";
import { ArchiveInspector } from "../components/ArchiveInspector";
import {
  CompatibilityFields,
  type CompatibilityDraft,
} from "../components/CompatibilityFields";
import { ProjectIcon } from "../components/ProjectIcon";
import { ProjectIconPicker } from "../components/ProjectIconPicker";
import { ReleaseEditModal } from "../components/ReleaseEditModal";
import { CompatibilitySummary } from "../components/CompatibilitySummary";
import {
  StorageLocations,
  SyncStorageModal,
} from "../components/StorageLocations";
import {
  backendNames,
  bytes,
  comma,
  CustomSelect,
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
  const { status } = useSession();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [draft, setDraft] = useState({
    name: project?.name ?? "",
    slug: project?.slug ?? "",
    summary: project?.summary ?? "",
    description: project?.description ?? "",
    type: project?.type ?? ("mod" as ProjectType),
    icon: project?.icon ?? "",
  });
  const [compatibility, setCompatibility] = useState<CompatibilityDraft>({
    gameVersions: project?.mc_versions?.join("\n") ?? "",
    loaders: project?.loaders?.join(", ") ?? "",
  });
  const [metadata, setMetadata] = useState<ArchiveInspection | null>(null);
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy) return;
    const form = new FormData(event.currentTarget);
    const body: ProjectInput = {
      ...draft,
      tags: split(form.get("tags")),
      mc_versions: parseCompatibilityList(compatibility.gameVersions),
      loaders: parseCompatibilityList(compatibility.loaders),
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
  function applyInspection(result: ArchiveInspection) {
    setMetadata(result);
    setDraft((current) => ({
      ...current,
      name: result.name || current.name,
      slug: result.slug || current.slug,
      summary: result.summary || current.summary,
      description: result.description || current.description,
      type: Object.hasOwn(typeNames, result.type)
        ? (result.type as ProjectType)
        : current.type,
      icon: result.icon || current.icon,
    }));
    setCompatibility({
      gameVersions: result.mc_versions?.join("\n") ?? "",
      loaders: result.loaders?.join(", ") ?? "",
    });
  }
  return (
    <Modal
      title={project ? "整理项目资料" : "新建项目档案"}
      onClose={() => {
        if (!busy) onClose();
      }}
    >
      <form className="form-stack" onSubmit={submit}>
        <ArchiveInspector
          onApply={applyInspection}
          maxBytes={status.max_upload_bytes}
          disabled={busy}
        />
        <CompatibilityFields
          value={compatibility}
          onChange={setCompatibility}
          metadata={metadata ?? undefined}
          disabled={busy}
          scope="project"
        />
        <ProjectIconPicker
          value={draft.icon}
          type={draft.type}
          onChange={(icon) => setDraft((current) => ({ ...current, icon }))}
          disabled={busy}
        />
        <div className="form-grid">
          <Field label="项目名称">
            <input
              name="name"
              required
              maxLength={120}
              value={draft.name}
              onChange={(event) =>
                setDraft((current) => ({
                  ...current,
                  name: event.target.value,
                }))
              }
              placeholder="给你的作品一个名字"
            />
          </Field>
          <Field label="项目标识" hint="小写字母、数字与连字符，用于识别项目。">
            <input
              name="slug"
              required
              pattern="[a-z0-9]+(?:-[a-z0-9]+)*"
              maxLength={80}
              value={draft.slug}
              onChange={(event) =>
                setDraft((current) => ({
                  ...current,
                  slug: event.target.value,
                }))
              }
              placeholder="my-workshop-project"
            />
          </Field>
        </div>
        <Field label="资源类型">
          <CustomSelect
            name="type"
            ariaLabel="资源类型"
            value={draft.type}
            onChange={(type) =>
              setDraft((current) => ({ ...current, type: type as ProjectType }))
            }
            options={Object.entries(typeNames).map(([value, label]) => ({
              value,
              label,
            }))}
            disabled={busy}
          />
        </Field>
        <Field label="一句话简介">
          <input
            name="summary"
            maxLength={300}
            value={draft.summary}
            onChange={(event) =>
              setDraft((current) => ({
                ...current,
                summary: event.target.value,
              }))
            }
            placeholder="它给世界带来什么？"
          />
        </Field>
        <Field label="项目说明">
          <textarea
            name="description"
            value={draft.description}
            onChange={(event) =>
              setDraft((current) => ({
                ...current,
                description: event.target.value,
              }))
            }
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
  const [gameFilter, setGameFilter] = useState("");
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
        matchesCompatibility(
          aggregateCompatibility([
            p,
            {
              mc_versions: p.aggregate_mc_versions ?? [],
              loaders: p.aggregate_loaders ?? [],
            },
          ]),
          gameFilter
        ) &&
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
        <div className="search">
          <Search size={16} />
          <input
            aria-label="筛选项目游戏兼容性"
            placeholder="Minecraft 游戏版本 / 平台声明…"
            value={gameFilter}
            onChange={(event) => setGameFilter(event.target.value)}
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
                    setGameFilter("");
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
              ? "试试其他关键词或声明文本。兼容范围不会自动展开；未声明不等于支持所有版本。"
              : "模组、整合包、数据包、资源包与光影，都可以拥有自己的版本记录。"}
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
                    <ProjectIcon
                      icon={project.icon}
                      type={project.type}
                      name={project.name}
                    />
                    <span className="tag">
                      {typeNames[project.type] ?? project.type}
                    </span>
                  </div>
                  <h3>{project.name}</h3>
                  <p>{project.summary || "这份档案还没有一句话简介。"}</p>
                  <CompatibilitySummary value={project} scope="project" />
                  <CompatibilitySummary
                    value={{
                      mc_versions: project.aggregate_mc_versions ?? [],
                      loaders: project.aggregate_loaders ?? [],
                    }}
                    scope="aggregate"
                  />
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
  const [releaseEditing, setReleaseEditing] = useState<Version | null>(null);
  const [syncing, setSyncing] = useState<Version | null>(null);
  const [gameFilter, setGameFilter] = useState("");
  if (state.loading) return <Loading />;
  if (state.error || !state.data)
    return <ErrorBox error={state.error} retry={state.reload} />;
  const { project, versions } = state.data;
  const aggregate = {
    mc_versions:
      project.aggregate_mc_versions ??
      aggregateCompatibility(versions ?? []).mc_versions,
    loaders:
      project.aggregate_loaders ??
      aggregateCompatibility(versions ?? []).loaders,
  };
  const visibleVersions = (versions ?? []).filter((version) =>
    matchesCompatibility(
      {
        mc_versions: version.mc_versions ?? [],
        loaders: version.loaders ?? [],
      },
      gameFilter
    )
  );
  return (
    <>
      <Link className="back-link" to="/app/projects">
        ← 返回项目档案
      </Link>
      <div className="detail-hero">
        <ProjectIcon
          icon={project.icon}
          type={project.type}
          name={project.name}
          size={32}
        />
        <div className="detail-copy">
          <span className="eyebrow">
            {typeNames[project.type] ?? project.type} / {project.slug}
          </span>
          <h1>{project.name}</h1>
          <p>{project.summary || "尚未填写项目简介。"}</p>
          <CompatibilitySummary value={project} scope="project" />
          <CompatibilitySummary value={aggregate} scope="aggregate" />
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
            <div className="panel-body compatibility-filter">
              <label htmlFor="release-compatibility-filter">
                筛选 Minecraft 游戏版本 / 平台
              </label>
              <input
                id="release-compatibility-filter"
                value={gameFilter}
                onChange={(event) => setGameFilter(event.target.value)}
                placeholder="按声明文本筛选，例如 1.21 或 fabric"
              />
              <small className="muted">
                仅匹配声明文字，不推断范围是否包含某个游戏版本。
              </small>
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
                上传文件后会自动解析版本元数据。
              </Empty>
            ) : visibleVersions.length === 0 ? (
              <Empty
                title="没有匹配的游戏版本声明。"
                action={
                  <button
                    className="button secondary"
                    onClick={() => setGameFilter("")}
                  >
                    清除兼容性筛选
                  </button>
                }
              >
                筛选只匹配声明文字；兼容范围不会自动展开，未声明的版本也不会被当作支持所有游戏版本。
              </Empty>
            ) : (
              [...visibleVersions]
                .sort((a, b) => b.created_at - a.created_at)
                .map((version) => (
                  <article className="version-item" key={version.id}>
                    <div className="version-title">
                      <h3>{version.name || version.version_number}</h3>
                      <span className="tag green">
                        发布 {version.version_number}
                      </span>
                      <span className="tag">{version.channel}</span>
                    </div>
                    <p>{version.changelog || "这个版本没有填写更新说明。"}</p>
                    <CompatibilitySummary value={version} />
                    <StorageLocations version={version} />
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
                          onClick={() => setSyncing(version)}
                        >
                          <RefreshCw size={13} />
                          同步文件
                        </button>
                        <button
                          className="button subtle"
                          onClick={() => setReleaseEditing(version)}
                        >
                          <Pencil size={13} />
                          编辑兼容性与资料
                        </button>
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
                          referrerPolicy="no-referrer"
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
      {releaseEditing && (
        <ReleaseEditModal
          projectId={project.id}
          version={releaseEditing}
          onClose={() => setReleaseEditing(null)}
          onSaved={() => {
            setReleaseEditing(null);
            state.reload();
          }}
        />
      )}
      {syncing && (
        <SyncStorageModal
          version={syncing}
          onClose={() => setSyncing(null)}
          onSaved={() => {
            setSyncing(null);
            state.reload();
          }}
        />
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
      else setError(new Error("链接已创建，但未能获取分享地址，请稍后重试。"));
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
        拿到链接的人可在有效期与次数限制内下载该版本，请仅分享给可信对象。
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
