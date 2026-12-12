import { useRef, useState, type FormEvent } from "react";
import { Camera, Lock, Trash2 } from "lucide-react";
import { useSession } from "../App";
import { displayNameError, profileApi, safeImageSource, type AdminProfile } from "../profile";
import { ErrorBox, Field, Loading, Notice, Submit, useLoad } from "../ui";
import { ImageCropperModal } from "./ImageCropperModal";
import { CredentialRecovery } from "./CredentialRecovery";

export function AdminProfileSettings() {
  const state = useLoad(profileApi.load);
  const { refresh } = useSession();
  const [profile, setProfile] = useState<AdminProfile | null>(null);
  const [source, setSource] = useState<File | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [saved, setSaved] = useState(false);
  const input = useRef<HTMLInputElement>(null);
  const current = profile ?? state.data;
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy || !current) return;
    const displayName = String(new FormData(event.currentTarget).get("display_name") ?? "").trim();
    const validation = displayNameError(displayName);
    if (validation) { setError(new Error(validation)); return; }
    setBusy(true); setError(null); setSaved(false);
    try { setProfile(await profileApi.save({ display_name: displayName })); setSaved(true); refresh(); }
    catch (error) { setError(error); } finally { setBusy(false); }
  }
  if (state.loading) return <Loading label="正在读取管理员资料…" />;
  if (state.error || !current) return <ErrorBox error={state.error} retry={state.reload} />;
  const image = safeImageSource(current.avatar);
  return <section className="settings-layout">
    <div className="settings-description"><h3>管理员资料</h3><p>显示名称与头像用于工作台展示。登录用户名不可在网页修改，必要时仅能由服务器管理员通过环境恢复变量调整。</p><CredentialRecovery /></div>
    <div className="settings-form admin-profile-card">
      <div className="admin-avatar-row"><div className="admin-avatar-preview">{image ? <img src={image} alt="管理员头像" draggable={false} /> : (current.display_name || current.username).slice(0,1).toUpperCase()}</div><div className="admin-avatar-meta"><strong>{current.display_name || current.username}</strong><small>上传后先裁剪、缩放与移动，再保存到真实账号。</small><div className="admin-avatar-actions"><button className="button secondary" disabled={busy} type="button" onClick={() => input.current?.click()}><Camera size={14} />更换头像</button>{image && <button type="button" className="button subtle" disabled={busy} onClick={async () => { setBusy(true); setError(null); try { setProfile(await profileApi.save({avatar:""})); refresh(); } catch(error) { setError(error); } finally {setBusy(false);} }}><Trash2 size={13}/>移除</button>}</div></div></div>
      <input ref={input} className="sr-file-input" type="file" accept="image/png,image/jpeg,image/webp" aria-label="上传管理员头像" onChange={(event) => { setSource(event.target.files?.[0] ?? null); event.target.value = ""; }} />
      <Field label="登录用户名（只读）"><div className="username-readonly-box" aria-readonly="true"><span className="username-readonly-value">{current.username}</span><span className="username-readonly-badge"><Lock size={11}/>只读</span></div></Field>
      <form className="form-stack" onSubmit={submit}><Field label="显示名称" hint="最多 64 个字符 / 128 个 UTF-8 字节；留空使用登录用户名显示。"><input name="display_name" defaultValue={current.display_name} maxLength={64} /></Field>{Boolean(error) && <ErrorBox error={error}/>} {saved && <Notice tone="success">资料已保存。</Notice>}<div className="form-actions"><Submit busy={busy}>保存显示名称</Submit></div></form>
      {source && <ImageCropperModal source={source} title="裁剪管理员头像" shape="circle" fileName="avatar.png" busy={busy} onCancel={() => { if (!busy) setSource(null); }} onConfirm={async ({file}) => { setBusy(true); try { setProfile(await profileApi.uploadAvatar(file)); setSource(null); refresh(); } finally { setBusy(false); } }} />}
    </div>
  </section>;
}
