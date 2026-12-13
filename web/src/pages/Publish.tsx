import { useState, type FormEvent } from "react";
import { Link, useParams } from "react-router-dom";
import { ArrowRight, Check, FileArchive, Upload, X } from "lucide-react";
import { api } from "../api";
import type { Version } from "../types";
import { useSession } from "../App";
import {
  CompatibilityFields,
  type CompatibilityDraft,
} from "../components/CompatibilityFields";
import { ConflictNotice } from "../components/ConflictNotice";
import { ArchiveInspector } from "../components/ArchiveInspector";
import type { ArchiveInspection } from "../archive";
import { StorageLocations } from "../components/StorageLocations";
import { CompatibilitySummary } from "../components/CompatibilitySummary";
import { appendCompatibility, parseCompatibilityList } from "../compatibility";
import {
  BackendSelect,
  bytes,
  CustomSelect,
  ErrorBox,
  Field,
  Heading,
  Loading,
  Notice,
  Submit,
  typeNames,
  useLoad,
} from "../ui";

export function Publish() {
  const { id = "" } = useParams();
  const project = useLoad(() => api.project(id), [id]);
  const { status } = useSession();
  const [file, setFile] = useState<File | null>(null);
  const [filename, setFilename] = useState("");
  const [releaseNumber, setReleaseNumber] = useState("");
  const [releaseName, setReleaseName] = useState("");
  const [inspection, setInspection] = useState<ArchiveInspection | null>(null);
  const [compatibility, setCompatibility] = useState<CompatibilityDraft>({
    gameVersions: "",
    loaders: "",
  });
  const [uploaded, setUploaded] = useState<Version | null>(null);
  const [done, setDone] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);

  async function upload(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!file || busy) return;
    if (status.max_upload_bytes && file.size > status.max_upload_bytes) {
      setError(
        new Error(`文件超过服务器限制 ${bytes(status.max_upload_bytes)}。`)
      );
      return;
    }
    const form = new FormData(event.currentTarget);
    form.set("file", file, filename.trim() || file.name);
    form.delete("filename");
    form.delete("game_versions_input");
    form.delete("loaders_input");
    appendCompatibility(form, {
      mc_versions: parseCompatibilityList(compatibility.gameVersions),
      loaders: parseCompatibilityList(compatibility.loaders),
    });
    if (!form.get("backend")) form.delete("backend");
    setBusy(true);
    setError(null);
    try {
      setUploaded(await api.uploadVersion(id, form));
    } catch (error) {
      setError(error);
    } finally {
      setBusy(false);
    }
  }

  async function confirmReview() {
    if (!uploaded || busy) return;
    setBusy(true);
    setError(null);
    try {
      // Multipart upload already publishes; confirmation does not create another release.
      await api.publishVersion(id, uploaded.id);
      setDone(true);
    } catch (error) {
      setError(error);
    } finally {
      setBusy(false);
    }
  }

  if (project.loading) return <Loading />;
  if (project.error || !project.data)
    return <ErrorBox error={project.error} retry={project.reload} />;
  const projectUrl = `/app/projects/${encodeURIComponent(id)}`;
  return (
    <>
      <Link className="back-link" to={projectUrl}>
        ← 返回 {project.data.project.name}
      </Link>
      <Heading
        eyebrow="ARCHIVE / NEW RELEASE"
        title="为这次迭代，留一份记录。"
        description="先核对游戏兼容性与作品发布版本号，再上传并发布文件。"
      />
      <div className="steps">
        <div className={`step ${!uploaded ? "active" : ""}`}>
          <span>01</span>核对并发布
        </div>
        <i />
        <div className={`step ${uploaded && !done ? "active" : ""}`}>
          <span>02</span>已发布档案
        </div>
        <i />
        <div className={`step ${done ? "active" : ""}`}>
          <span>03</span>核对完成
        </div>
      </div>
      {Boolean(error) && <ErrorBox error={error} />}
      <ConflictNotice error={error} />
      {done ? (
        <section className="panel">
          <div className="empty">
            <div className="empty-icon">
              <Check size={26} />
            </div>
            <h2>已发布版本，核对完成。</h2>
            <p>发布版本 {uploaded?.version_number} 已发布并完成核对。</p>
            <Link className="button primary" to={projectUrl}>
              查看版本档案
              <ArrowRight size={16} />
            </Link>
          </div>
        </section>
      ) : !uploaded ? (
        <div className="panel">
          <div className="panel-body">
            <form className="form-stack" onSubmit={upload}>
              <label className="upload-zone">
                <Upload size={30} strokeWidth={1.2} />
                <strong>{file ? file.name : "选择要发布的资源文件"}</strong>
                <small>
                  JAR / ZIP / MRPACK
                  {status.max_upload_bytes
                    ? ` · 最大 ${bytes(status.max_upload_bytes)}`
                    : ""}
                </small>
                <input
                  type="file"
                  name="file"
                  accept=".jar,.zip,.mrpack"
                  aria-label="选择要上传的资源文件"
                  required={!file}
                  disabled={busy}
                  onChange={(event) => {
                    const selected = event.target.files?.[0] ?? null;
                    setFile(selected);
                    setFilename(selected?.name ?? "");
                    setError(null);
                  }}
                />
              </label>
              {file && (
                <div className="file-detail">
                  <FileArchive size={23} />
                  <div>
                    <strong className="copyable">{file.name}</strong>
                    <small>{bytes(file.size)}</small>
                  </div>
                  <button
                    className="icon-button"
                    type="button"
                    disabled={busy}
                    onClick={() => {
                      setFile(null);
                      setFilename("");
                    }}
                    aria-label="移除文件"
                  >
                    <X size={17} />
                  </button>
                </div>
              )}
              <ArchiveInspector
                file={file}
                maxBytes={status.max_upload_bytes}
                disabled={busy}
                onApply={(value) => {
                  setInspection(value);
                  setCompatibility({
                    gameVersions: value.mc_versions?.join("\n") ?? "",
                    loaders: value.loaders?.join(", ") ?? "",
                  });
                  if (value.version) setReleaseNumber(value.version);
                  if (value.name) setReleaseName(value.name);
                }}
              />
              <CompatibilityFields
                value={compatibility}
                onChange={setCompatibility}
                metadata={inspection}
                disabled={busy}
              />
              <div className="form-grid">
                <Field
                  label="发布版本号"
                  hint="作品自身的版本，例如 2.0.0；不是 Minecraft 游戏版本。留空时使用档案声明。"
                >
                  <input
                    name="version_number"
                    value={releaseNumber}
                    onChange={(event) => setReleaseNumber(event.target.value)}
                    maxLength={200}
                    placeholder="例如 2.0.0"
                  />
                </Field>
                <Field label="发布名称（可选）">
                  <input
                    name="name"
                    maxLength={200}
                    value={releaseName}
                    onChange={(event) => setReleaseName(event.target.value)}
                  />
                </Field>
                <Field label="发布通道">
                  <CustomSelect
                    name="channel"
                    ariaLabel="发布通道"
                    defaultValue="release"
                    options={[
                      { value: "release", label: "正式版 Release" },
                      { value: "beta", label: "测试版 Beta" },
                      { value: "alpha", label: "预览版 Alpha" },
                    ]}
                    disabled={busy}
                  />
                </Field>
                <Field label="存储位置">
                  <BackendSelect disabled={busy} />
                </Field>
              </div>
              <Field
                label="产物文件名"
                hint="同一项目不允许重复文件名。发生冲突时迭代发布版本号，并在此重新命名产物；不会修改本机原文件。"
              >
                <input
                  name="filename"
                  value={filename}
                  onChange={(event) => setFilename(event.target.value)}
                  placeholder="example-2.0.0.jar"
                  required
                  maxLength={255}
                  pattern={String.raw`[^\/\\]+`}
                />
              </Field>
              <Field label="这次更新了什么？">
                <textarea name="changelog" maxLength={20000} />
              </Field>
              <Notice tone="warning">
                点击「上传并发布」会直接发布，并非暂存草稿。游戏兼容性留空表示尚未声明；同一游戏版本可以发布多次不同的作品更新。
              </Notice>
              <div className="form-actions">
                <Submit busy={busy}>
                  上传并发布
                  <ArrowRight size={16} />
                </Submit>
              </div>
            </form>
          </div>
        </div>
      ) : (
        <section className="panel">
          <div className="panel-heading">
            <div>
              <span className="eyebrow">PUBLISHED</span>
              <h2>核对已发布版本</h2>
            </div>
            <span className="tag green">
              {typeNames[uploaded.metadata.type] || uploaded.metadata.type}
            </span>
          </div>
          <div className="panel-body">
            <Notice>
              版本已发布。离开此页不会撤销发布；需要修改兼容信息时可在项目的版本档案中编辑。
            </Notice>
            <div className="file-detail">
              <FileArchive size={25} />
              <div>
                <strong className="copyable">{uploaded.filename}</strong>
                <small>{bytes(uploaded.size)}</small>
              </div>
            </div>
            <CompatibilitySummary value={uploaded} />
            <StorageLocations version={uploaded} />
            {uploaded.metadata.warnings?.map((warning, index) => (
              <Notice key={index} tone="warning">
                {warning}
              </Notice>
            ))}
            <dl className="metadata-grid">
              {[
                ["名称", uploaded.metadata.name],
                ["发布版本号", uploaded.version_number],
                ["Minecraft 游戏版本", uploaded.mc_versions?.join(" / ")],
                ["加载器 / 平台", uploaded.loaders?.join(" / ")],
                ["作者", uploaded.metadata.authors?.join("、")],
                ["许可证", uploaded.metadata.license],
                ["运行环境", uploaded.metadata.environment],
                ["Mod ID", uploaded.metadata.mod_id],
              ].map(([label, value]) => (
                <div key={label}>
                  <dt>{label}</dt>
                  <dd>{value || "尚未声明"}</dd>
                </div>
              ))}
            </dl>
            <Field label="SHA-512">
              <p className="hash">{uploaded.sha512 || "暂无"}</p>
            </Field>
            <div className="form-actions">
              <Link className="button secondary" to={projectUrl}>
                查看已发布版本
              </Link>
              <button
                className="button primary"
                disabled={busy}
                onClick={confirmReview}
              >
                {busy ? "正在确认…" : "确认核对完成"}
                <ArrowRight size={16} />
              </button>
            </div>
          </div>
        </section>
      )}
    </>
  );
}
