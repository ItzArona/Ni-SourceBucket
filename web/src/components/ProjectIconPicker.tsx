import { useRef, useState } from "react";
import { ImagePlus, Scissors, Trash2 } from "lucide-react";
import { ImageCropperModal } from "./ImageCropperModal";
import { ProjectIcon } from "./ProjectIcon";

export function ProjectIconPicker({ value, type, onChange, disabled = false }: { value: string; type: string; onChange: (value: string) => void; disabled?: boolean }) {
  const input = useRef<HTMLInputElement>(null);
  const [source, setSource] = useState<File | string | null>(null);
  return <div className="project-icon-field">
    <ProjectIcon icon={value} type={type} name="当前项目" size={28} />
    <div className="project-icon-field-info"><strong>项目图标</strong><small>选择图片后裁剪；只有保存项目资料才会提交，不会丢失正在编辑的内容。</small><div className="project-icon-field-actions">
      <button type="button" className="button secondary" disabled={disabled} onClick={() => input.current?.click()}><ImagePlus size={14}/>选择图片</button>
      {value && <><button type="button" className="button subtle" disabled={disabled} onClick={() => setSource(value)}><Scissors size={13}/>重新裁剪</button><button type="button" className="button subtle" disabled={disabled} onClick={() => onChange("")}><Trash2 size={13}/>移除</button></>}
    </div></div>
    <input ref={input} className="sr-file-input" type="file" accept="image/png,image/jpeg,image/webp" aria-label="选择项目图标" disabled={disabled} onChange={(event) => { setSource(event.target.files?.[0] ?? null); event.target.value = ""; }} />
    {source && <ImageCropperModal source={source} title="裁剪项目图标" shape="rounded" fileName="project-icon.png" onCancel={() => setSource(null)} onConfirm={({ dataUrl }) => { onChange(dataUrl); setSource(null); }} />}
  </div>;
}
