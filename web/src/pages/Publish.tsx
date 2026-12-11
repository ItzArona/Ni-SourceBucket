import { useState, type FormEvent } from "react";
import { Link, useParams } from "react-router-dom";
import { ArrowRight, Check, FileArchive, Upload, X } from "lucide-react";
import { api } from "../api";
import type { Version } from "../types";
import { useSession } from "../App";
import {
  BackendSelect,
  bytes,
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
    form.set("file", file);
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
      // Multipart upload already publishes; this endpoint is an idempotent confirmation.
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
        eyebrow="ARCHIVE / NEW VERSION"
        title="为这次迭代，留一份记录。"
        description="上传文件后自动解析元数据并发布版本。"
      />
      <div className="steps">
        <div className={`step ${!uploaded ? "active" : ""}`}>
          <span>01</span>上传并发布
        </div>
        <i />
        <div className={`step ${uploaded && !done ? "active" : ""}`}>
          <span>02</span>核对档案
        </div>
        <i />
        <div className={`step ${done ? "active" : ""}`}>
          <span>03</span>核对完成
        </div>
      </div>
      {Boolean(error) && <ErrorBox error={error} />}
      {done ? (
        <section className="panel">
          <div className="empty">
            <div className="empty-icon">
              <Check size={26} />
            </div>
            <h2>已发布版本，核对完成。</h2>
            <p>版本 {uploaded?.version_number} 已发布并完成核对。</p>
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
                <strong>{file ? file.name : "选择文件，或拖放到这里"}</strong>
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
                    setFile(event.target.files?.[0] ?? null);
                    setError(null);
                  }}
                />
              </label>
              {file && (
                <div className="file-detail">
                  <FileArchive size={23} />
                  <div>
                    <strong>{file.name}</strong>
                    <small>{bytes(file.size)}</small>
                  </div>
                  <button
                    className="icon-button"
                    type="button"
                    disabled={busy}
                    onClick={() => setFile(null)}
                    aria-label="移除文件"
                  >
                    <X size={17} />
                  </button>
                </div>
              )}
              <div className="form-grid">
                <Field
                  label="版本号（可选）"
                  hint="留空时使用文件中解析出的版本号。"
                >
                  <input name="version_number" maxLength={100} />
                </Field>
                <Field label="版本名称（可选）">
                  <input name="name" maxLength={200} />
                </Field>
                <Field label="发布通道">
                  <select name="channel" defaultValue="release">
                    <option value="release">正式版 Release</option>
                    <option value="beta">测试版 Beta</option>
                    <option value="alpha">预览版 Alpha</option>
                  </select>
                </Field>
                <Field label="存储位置">
                  <BackendSelect />
                </Field>
              </div>
              <Field label="这次更新了什么？">
                <textarea name="changelog" maxLength={20000} />
              </Field>
              <Notice tone="warning">
                点击「上传并发布」后将直接解析并发布该版本，请在提交前核对文件信息。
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
            <Notice>版本已发布，核对下方解析信息无误后点击确认即可。</Notice>
            <div className="file-detail">
              <FileArchive size={25} />
              <div>
                <strong>{uploaded.filename}</strong>
                <small>{bytes(uploaded.size)}</small>
              </div>
            </div>
            {uploaded.metadata.warnings?.map((warning, index) => (
              <Notice key={index} tone="warning">
                {warning}
              </Notice>
            ))}
            <dl className="metadata-grid">
              {[
                ["名称", uploaded.metadata.name],
                ["版本", uploaded.version_number],
                ["Minecraft", uploaded.mc_versions?.join(" / ")],
                ["加载器", uploaded.loaders?.join(" / ")],
                ["作者", uploaded.metadata.authors?.join("、")],
                ["许可证", uploaded.metadata.license],
                ["运行环境", uploaded.metadata.environment],
                ["Mod ID", uploaded.metadata.mod_id],
              ].map(([label, value]) => (
                <div key={label}>
                  <dt>{label}</dt>
                  <dd>{value || "文件中未声明"}</dd>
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
