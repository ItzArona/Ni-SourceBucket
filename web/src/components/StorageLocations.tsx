import { useState } from "react";
import { RefreshCw } from "lucide-react";
import { api } from "../api";
import type { StorageBackend, Version } from "../types";
import { storageLabels, versionBackends } from "../storage";
import { CustomSelect, ErrorBox, Field, Loading, Modal, Notice, Submit, useLoad } from "../ui";

export function StorageLocations({ version }: { version: Version }) {
  return <div className="compatibility-summary storage-locations">
    <small>此发布的存储位置</small>
    <div className="tag-list">{versionBackends(version).map((backend) =>
      <span className="tag" key={backend}>{storageLabels[backend] ?? backend}</span>)}
    </div>
    {!!version.sync_failures?.length && <Notice tone="warning">
      主文件已发布，以下副本同步失败，可稍后手动重试：{version.sync_failures.map((backend) => storageLabels[backend]).join("、")}
    </Notice>}
  </div>;
}

export function SyncStorageModal({ version, onClose, onSaved }: {
  version: Version; onClose: () => void; onSaved: () => void;
}) {
  const state = useLoad(() => api.storageOptions());
  const [backend, setBackend] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const existing = versionBackends(version);
  const options = (state.data?.backends ?? []).filter((item) => !existing.includes(item))
    .map((value) => ({ value, label: storageLabels[value] }));
  const selected = options.some((item) => item.value === backend) ? backend : options[0]?.value ?? "";
  return <Modal title={`同步文件 · ${version.version_number}`} onClose={() => { if (!busy) onClose(); }}>
    <StorageLocations version={version} />
    <Notice>同步会保留原文件和所有现有副本，校验文件完整性后添加新的存储位置，不重复发布版本。</Notice>
    {state.loading ? <Loading label="正在检查可用存储…" /> : state.error ? <ErrorBox error={state.error} retry={state.reload} /> :
      !options.length ? <Notice>所有已连接的存储均已有副本。如需其他来源，请先在工坊设置中连接。</Notice> :
      <form className="form-stack" onSubmit={async (event) => {
        event.preventDefault();
        if (!selected || busy) return;
        setBusy(true); setError(null);
        try {
          await api.syncVersion(version.project_id, version.id, selected as StorageBackend);
          onSaved();
        } catch (failure) { setError(failure); }
        finally { setBusy(false); }
      }}>
        <Field label="同步到"><CustomSelect value={selected} options={options} onChange={setBackend} disabled={busy} ariaLabel="同步目标" /></Field>
        {!!error && <ErrorBox error={error} />}
        <div className="form-actions"><Submit busy={busy}><RefreshCw size={15} />同步文件</Submit></div>
      </form>}
  </Modal>;
}
