import { useEffect, useId, useRef, useState } from "react";
import { FileArchive, FileSearch, LoaderCircle, Upload, X } from "lucide-react";
import { inspectArchive, type ArchiveInspection } from "../archive";
import { compatibilityFeedback } from "../compatibility";
import { bytes, ErrorBox, typeNames } from "../ui";
import "../compatibility.css";

export function ArchiveInspector({
  file: suppliedFile,
  onApply,
  maxBytes,
  disabled = false,
}: {
  file?: File | null;
  onApply: (result: ArchiveInspection) => void;
  maxBytes?: number;
  disabled?: boolean;
}) {
  const [localFile, setLocalFile] = useState<File | null>(null);
  const file = suppliedFile === undefined ? localFile : suppliedFile;
  const [result, setResult] = useState<ArchiveInspection | null>(null);
  const [busy, setBusy] = useState(false);
  const [dragging, setDragging] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [applied, setApplied] = useState(false);
  const controller = useRef<AbortController | null>(null);
  const inputId = useId();
  const locked = disabled || busy;

  useEffect(() => {
    controller.current?.abort();
    setResult(null);
    setError(null);
    setApplied(false);
    setBusy(false);
    return () => controller.current?.abort();
  }, [file]);

  function chooseFile(next: File | null) {
    if (locked || !next) return;
    if (!/\.(jar|zip|mrpack)$/i.test(next.name)) {
      setError(new Error("请选择 JAR、ZIP 或 MRPACK 档案。"));
      return;
    }
    if (maxBytes && next.size > maxBytes) {
      setError(new Error(`档案超过服务器限制 ${bytes(maxBytes)}。`));
      return;
    }
    setError(null);
    setLocalFile(next);
  }

  async function inspect() {
    if (!file || locked) return;
    if (maxBytes && file.size > maxBytes) {
      setError(new Error(`档案超过服务器限制 ${bytes(maxBytes)}。`));
      return;
    }
    const request = new AbortController();
    controller.current?.abort();
    controller.current = request;
    setBusy(true);
    setError(null);
    setApplied(false);
    try {
      const value = await inspectArchive(file, request.signal);
      if (!request.signal.aborted) setResult(value);
    } catch (error) {
      if (!request.signal.aborted) setError(error);
    } finally {
      if (!request.signal.aborted) setBusy(false);
    }
  }

  return (
    <section className="archive-inspector" aria-label="从资源档案自动识别">
      {suppliedFile === undefined && (
        <div
          className={`archive-picker ${dragging ? "is-dragging" : ""} ${
            file ? "has-file" : ""
          }`}
          onDragOver={(event) => {
            event.preventDefault();
            if (!locked && event.dataTransfer.types.includes("Files")) {
              event.dataTransfer.dropEffect = "copy";
              setDragging(true);
            }
          }}
          onDragLeave={(event) => {
            if (
              !event.currentTarget.contains(event.relatedTarget as Node | null)
            )
              setDragging(false);
          }}
          onDrop={(event) => {
            event.preventDefault();
            setDragging(false);
            chooseFile(event.dataTransfer.files[0] ?? null);
          }}
        >
          <input
            id={inputId}
            className="visually-hidden"
            type="file"
            accept=".jar,.zip,.mrpack"
            aria-label="选择用于自动识别的档案"
            disabled={locked}
            onChange={(event) => {
              chooseFile(event.target.files?.[0] ?? null);
              event.target.value = "";
            }}
          />
          <label className="archive-picker-target" htmlFor={inputId}>
            <span className="archive-picker-icon" aria-hidden="true">
              {file ? <FileArchive size={23} /> : <Upload size={23} />}
            </span>
            <span className="archive-picker-copy">
              <strong>{file ? file.name : "选择档案，或拖放到这里"}</strong>
              <small>
                {file
                  ? `${bytes(file.size)} · 点击更换文件`
                  : "JAR / ZIP / MRPACK · 仅读取信息，不会发布"}
              </small>
            </span>
            <span className="archive-picker-action" aria-hidden="true">
              {file ? "更换" : "选择文件"}
            </span>
          </label>
          {file && (
            <button
              type="button"
              className="icon-button archive-picker-remove"
              aria-label="移除识别档案"
              disabled={locked}
              onClick={() => setLocalFile(null)}
            >
              <X size={16} />
            </button>
          )}
        </div>
      )}
      <div className="artifact-inspect">
        <button
          type="button"
          className="button secondary"
          disabled={!file || locked}
          onClick={inspect}
        >
          {busy ? (
            <LoaderCircle className="spin" size={16} />
          ) : (
            <FileSearch size={16} />
          )}
          {busy ? "正在检查档案…" : "自动识别档案信息"}
        </button>
        <p>读取元数据后，由你确认是否填入表单。</p>
      </div>
      {Boolean(error) && <ErrorBox error={error} />}
      {result && (
        <div className="archive-inspection-result">
          <dl className="metadata-grid">
            <div>
              <dt>档案名称</dt>
              <dd>{result.name || "未声明"}</dd>
            </div>
            <div>
              <dt>资源类型</dt>
              <dd>{typeNames[result.type] ?? result.type}</dd>
            </div>
            <div>
              <dt>发布版本号</dt>
              <dd>{result.version || "未声明"}</dd>
            </div>
            <div>
              <dt>Minecraft 游戏版本</dt>
              <dd>
                {result.mc_versions?.join(" / ") || "未声明 · 请手动确认"}
              </dd>
            </div>
          </dl>
          <p>{compatibilityFeedback(result)}</p>
          {result.warnings?.map((warning, index) => (
            <p
              className="compatibility-warning copyable"
              key={`${index}-${warning}`}
            >
              {warning}
            </p>
          ))}
          <button
            className="button secondary"
            type="button"
            disabled={locked}
            onClick={() => {
              onApply(result);
              setApplied(true);
            }}
          >
            {applied ? "再次应用识别信息" : "将识别结果填入表单"}
          </button>
          <small role="status">
            {applied
              ? "已填入，请继续人工核对；你仍可修改所有字段。"
              : "应用将替换表单中可识别的字段。只检查不会覆盖你正在编辑的内容。"}
          </small>
        </div>
      )}
    </section>
  );
}
