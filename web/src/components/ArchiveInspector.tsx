import { useEffect, useRef, useState } from "react";
import { FileSearch, LoaderCircle } from "lucide-react";
import { inspectArchive, type ArchiveInspection } from "../archive";
import { compatibilityFeedback } from "../compatibility";
import { bytes, ErrorBox, typeNames } from "../ui";
import "../compatibility.css";

export function ArchiveInspector({ file: suppliedFile, onApply, maxBytes, disabled = false }: { file?: File | null; onApply: (result: ArchiveInspection) => void; maxBytes?: number; disabled?: boolean }) {
  const [localFile, setLocalFile] = useState<File | null>(null);
  const file = suppliedFile === undefined ? localFile : suppliedFile;
  const [result, setResult] = useState<ArchiveInspection | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [applied, setApplied] = useState(false);
  const controller = useRef<AbortController | null>(null);
  useEffect(() => {
    controller.current?.abort();
    setResult(null);
    setError(null);
    setApplied(false);
    setBusy(false);
    return () => controller.current?.abort();
  }, [file]);
  async function inspect() {
    if (!file || busy || disabled) return;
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
      {suppliedFile === undefined && <label className="archive-file-label"><span>选择档案用于自动识别（不会发布）</span><input type="file" accept=".jar,.zip,.mrpack" disabled={disabled || busy} onChange={(event) => setLocalFile(event.target.files?.[0] ?? null)} /></label>}
      <div className="artifact-inspect"><button type="button" className="button secondary" disabled={!file || busy || disabled} onClick={inspect}>{busy ? <LoaderCircle className="spin" size={16} /> : <FileSearch size={16} />}{busy ? "正在检查档案…" : "自动识别档案信息"}</button><p>读取真实元数据，不创建项目、不发布文件；检查完成后需明确应用。</p></div>
      {Boolean(error) && <ErrorBox error={error} />}
      {result && <div className="archive-inspection-result">
        <dl className="metadata-grid"><div><dt>档案名称</dt><dd>{result.name || "未声明"}</dd></div><div><dt>资源类型</dt><dd>{typeNames[result.type] ?? result.type}</dd></div><div><dt>发布版本号</dt><dd>{result.version || "未声明"}</dd></div><div><dt>Minecraft 游戏版本</dt><dd>{result.mc_versions?.join(" / ") || "未声明 · 请手动确认"}</dd></div></dl>
        <p>{compatibilityFeedback(result)}</p>
        {result.warnings?.map((warning, index) => <p className="compatibility-warning copyable" key={`${index}-${warning}`}>{warning}</p>)}
        <button className="button secondary" type="button" disabled={disabled || busy} onClick={() => { onApply(result); setApplied(true); }}>{applied ? "再次应用识别信息" : "将识别结果填入表单"}</button>
        <small role="status">{applied ? "已填入，请继续人工核对；你仍可修改所有字段。" : "应用将替换表单中可识别的字段。只检查不会覆盖你正在编辑的内容。"}</small>
      </div>}
    </section>
  );
}
