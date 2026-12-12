import { useState, type FormEvent } from "react";
import type { Version } from "../types";
import { updateRelease } from "../release";
import { parseCompatibilityList } from "../compatibility";
import { CompatibilityFields, type CompatibilityDraft } from "./CompatibilityFields";
import { CustomSelect, ErrorBox, Field, Modal, Notice, Submit, text } from "../ui";

export function ReleaseEditModal({ projectId, version, onClose, onSaved }: { projectId: string; version: Version; onClose: () => void; onSaved: () => void }) {
  const [compatibility, setCompatibility] = useState<CompatibilityDraft>({ gameVersions: version.mc_versions?.join("\n") ?? "", loaders: version.loaders?.join(", ") ?? "" });
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy) return;
    const form = new FormData(event.currentTarget);
    setBusy(true);
    setError(null);
    try {
      await updateRelease(projectId, version.id, { name: text(form, "name"), channel: text(form, "channel"), changelog: text(form, "changelog"), mc_versions: parseCompatibilityList(compatibility.gameVersions), loaders: parseCompatibilityList(compatibility.loaders) });
      onSaved();
    } catch (error) { setError(error); } finally { setBusy(false); }
  }
  return <Modal title={`编辑发布资料 · ${version.version_number}`} onClose={() => { if (!busy) onClose(); }}>
    <form className="form-stack" onSubmit={submit}>
      <Notice>发布版本号与产物文件名不可更改。需要替换产物时，请迭代发布版本号并重新命名文件后创建新发布。</Notice>
      <dl className="metadata-grid"><div><dt>发布版本号（只读）</dt><dd>{version.version_number}</dd></div><div><dt>产物文件名（只读）</dt><dd>{version.filename}</dd></div></dl>
      <CompatibilityFields value={compatibility} onChange={setCompatibility} metadata={version.metadata} disabled={busy} />
      <Field label="发布名称"><input name="name" defaultValue={version.name} maxLength={200} /></Field>
      <Field label="发布通道"><CustomSelect name="channel" ariaLabel="发布通道" defaultValue={version.channel} options={[{value:"release",label:"正式版 Release"},{value:"beta",label:"测试版 Beta"},{value:"alpha",label:"预览版 Alpha"}]} disabled={busy} /></Field>
      <Field label="更新说明"><textarea name="changelog" defaultValue={version.changelog} maxLength={20000} /></Field>
      {Boolean(error) && <ErrorBox error={error} />}
      <div className="form-actions"><button className="button secondary" type="button" disabled={busy} onClick={onClose}>取消</button><Submit busy={busy}>保存发布资料</Submit></div>
    </form>
  </Modal>;
}
