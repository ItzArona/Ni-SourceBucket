import { useEffect, useId, useRef, useState, type ReactNode } from "react";
import {
  AlertCircle,
  Archive,
  Check,
  Copy,
  LoaderCircle,
  RefreshCw,
  X,
} from "lucide-react";
import { ApiError } from "./api";

export const typeNames: Record<string, string> = {
  mod: "模组",
  modpack: "整合包",
  resourcepack: "资源包",
  shader: "光影",
};
export const backendNames: Record<string, string> = {
  local: "本地加密存储",
  github_release: "GitHub Release",
  github_contents: "GitHub Contents",
  github_gist: "GitHub Gist",
};
export function date(value: number) {
  return value
    ? new Intl.DateTimeFormat("zh-CN", {
        year: "numeric",
        month: "short",
        day: "numeric",
      }).format(value * 1000)
    : "尚无记录";
}
export function bytes(value: number) {
  if (!Number.isFinite(value)) return "—";
  if (value < 1024) return `${value} B`;
  const index = Math.min(Math.floor(Math.log(value) / Math.log(1024)), 3);
  return `${(value / 1024 ** index).toFixed(index === 1 ? 0 : 1)} ${
    ["B", "KB", "MB", "GB"][index]
  }`;
}
export function comma(value: number) {
  return new Intl.NumberFormat("zh-CN").format(value);
}
export function split(value: FormDataEntryValue | null) {
  return String(value ?? "")
    .split(/[,，\n]/)
    .map((item) => item.trim())
    .filter(Boolean);
}
export function text(form: FormData, key: string) {
  return String(form.get(key) ?? "").trim();
}
export function expiry(value: string) {
  return value ? Math.floor(new Date(value).getTime() / 1000) : 0;
}
export function message(error: unknown) {
  return error instanceof Error ? error.message : "操作未完成，请稍后重试。";
}

export function useLoad<T>(
  loader: () => Promise<T>,
  dependencies: unknown[] = []
) {
  const current = useRef(loader);
  current.current = loader;
  const [state, setState] = useState<{
    data: T | null;
    error: unknown;
    loading: boolean;
  }>({ data: null, error: null, loading: true });
  const [revision, setRevision] = useState(0);
  useEffect(() => {
    let active = true;
    setState({ data: null, error: null, loading: true });
    current
      .current()
      .then((data) => {
        if (active) setState({ data, error: null, loading: false });
      })
      .catch((error) => {
        if (active) setState({ data: null, error, loading: false });
      });
    return () => {
      active = false;
    };
  }, [revision, ...dependencies]);
  return { ...state, reload: () => setRevision((value) => value + 1) };
}
export function Loading({ label = "正在读取档案…" }: { label?: string }) {
  return (
    <div className="loading" role="status">
      <LoaderCircle className="spin" size={21} />
      <span>{label}</span>
    </div>
  );
}
export function ErrorBox({
  error,
  retry,
}: {
  error: unknown;
  retry?: () => void;
}) {
  return (
    <div className="notice danger" role="alert">
      <AlertCircle size={19} />
      <div>
        <strong>
          {error instanceof ApiError && error.status === 403
            ? "没有访问权限"
            : "这次没有顺利完成"}
        </strong>
        <p>{message(error)}</p>
        {error instanceof ApiError && error.status === 401 && (
          <a href="/login">重新登录</a>
        )}
      </div>
      {retry && (
        <button
          className="icon-button"
          type="button"
          onClick={retry}
          aria-label="重试"
        >
          <RefreshCw size={17} />
        </button>
      )}
    </div>
  );
}
export function Notice({
  children,
  tone = "info",
}: {
  children: ReactNode;
  tone?: "info" | "success" | "warning";
}) {
  return (
    <div className={`notice ${tone}`} role="status">
      {tone === "success" ? <Check size={18} /> : <AlertCircle size={18} />}
      <div>{children}</div>
    </div>
  );
}
export function Empty({
  title,
  children,
  action,
}: {
  title: string;
  children?: ReactNode;
  action?: ReactNode;
}) {
  return (
    <div className="empty">
      <div className="empty-icon">
        <Archive size={29} strokeWidth={1.3} />
      </div>
      <h3>{title}</h3>
      <p>{children}</p>
      {action}
    </div>
  );
}
export function Heading({
  eyebrow,
  title,
  description,
  action,
}: {
  eyebrow: string;
  title: string;
  description?: string;
  action?: ReactNode;
}) {
  return (
    <div className="page-heading">
      <div>
        <span className="eyebrow">{eyebrow}</span>
        <h1>{title}</h1>
        {description && <p>{description}</p>}
      </div>
      {action && <div className="heading-action">{action}</div>}
    </div>
  );
}
export function Field({
  label,
  hint,
  children,
  className = "",
}: {
  label: string;
  hint?: string;
  children: ReactNode;
  className?: string;
}) {
  const ref = useRef<HTMLDivElement>(null);
  const fieldId = useId();
  useEffect(() => {
    const input = ref.current?.querySelector("input,textarea,select");
    const labelEl = ref.current?.querySelector("label");
    if (input && labelEl) {
      if (!input.id) input.id = fieldId;
      labelEl.htmlFor = input.id;
    }
  }, [fieldId]);
  return (
    <div className={`field ${className}`} ref={ref}>
      <label>{label}</label>
      {children}
      {hint && <small>{hint}</small>}
    </div>
  );
}
export function Modal({
  title,
  onClose,
  children,
}: {
  title: string;
  onClose: () => void;
  children: ReactNode;
}) {
  const ref = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    const dialog = ref.current;
    const previous = document.activeElement as HTMLElement | null;
    dialog?.showModal();
    return () => {
      dialog?.close();
      previous?.focus();
    };
  }, []);
  return (
    <dialog
      ref={ref}
      className="modal"
      aria-label={title}
      onCancel={(event) => {
        event.preventDefault();
        onClose();
      }}
    >
      <div className="modal-head">
        <h2>{title}</h2>
        <button
          className="icon-button"
          onClick={onClose}
          type="button"
          aria-label="关闭"
        >
          <X size={20} />
        </button>
      </div>
      {children}
    </dialog>
  );
}
export function Secret({
  value,
  label = "仅此一次，请立即妥善保存",
}: {
  value: string;
  label?: string;
}) {
  const [copied, setCopied] = useState(false);
  const [error, setError] = useState("");
  return (
    <div className="secret">
      <strong>{label}</strong>
      <div className="secret-value">
        <code>{value}</code>
        <button
          type="button"
          className="icon-button"
          aria-label="复制"
          onClick={async () => {
            try {
              await navigator.clipboard.writeText(value);
              setCopied(true);
              setError("");
            } catch {
              setError("浏览器未授予剪贴板权限，请手动复制。");
            }
          }}
        >
          {copied ? <Check size={18} /> : <Copy size={18} />}
        </button>
      </div>
      <small role="status">
        {error ||
          (copied
            ? "已复制到剪贴板。"
            : "此内容不会保存到浏览器；关闭后将无法再次查看。")}
      </small>
    </div>
  );
}
export function Submit({
  busy,
  children = "保存更改",
}: {
  busy: boolean;
  children?: ReactNode;
}) {
  return (
    <button className="button primary" disabled={busy} type="submit">
      {busy && <LoaderCircle className="spin" size={16} />}
      {busy ? "处理中…" : children}
    </button>
  );
}
export function BackendSelect({ value }: { value?: string }) {
  return (
    <select name="backend" defaultValue={value ?? ""}>
      <option value="">使用服务端默认存储</option>
      {Object.entries(backendNames).map(([key, label]) => (
        <option key={key} value={key}>
          {label}
        </option>
      ))}
    </select>
  );
}
