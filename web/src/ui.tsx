import {
  useEffect,
  useId,
  useRef,
  useState,
  type KeyboardEvent as ReactKeyboardEvent,
  type ReactNode,
} from "react";
import {
  AlertCircle,
  Archive,
  Check,
  ChevronDown,
  Copy,
  LoaderCircle,
  RefreshCw,
  X,
} from "lucide-react";
import { api, ApiError } from "./api";
import { errorMessage } from "./errorMessages";

export const typeNames: Record<string, string> = {
  mod: "模组",
  modpack: "整合包",
  resourcepack: "资源包",
  shader: "光影",
  datapack: "数据包",
};
export const backendNames: Record<string, string> = {
  local: "本地加密存储",
  github_release: "GitHub Releases",
  cnb_release: "CNB Releases",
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
  return errorMessage(
    error instanceof Error
      ? error.message
      : typeof error === "string"
      ? error
      : "",
    error instanceof ApiError ? error.status : undefined
  );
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
    <div className="notice danger" role="alert" aria-atomic="true">
      <span className="notice-icon" aria-hidden="true">
        <AlertCircle size={18} />
      </span>
      <div className="notice-content">{message(error)}</div>
      {retry && (
        <button
          className="icon-button"
          type="button"
          onClick={retry}
          aria-label="重试"
        >
          <RefreshCw size={17} aria-hidden="true" />
        </button>
      )}
    </div>
  );
}
export function Notice({
  children,
  tone = "info",
  icon,
}: {
  children: ReactNode;
  tone?: "info" | "success" | "warning";
  icon?: ReactNode;
}) {
  return (
    <div className={`notice ${tone}`} role="status">
      <span className="notice-icon" aria-hidden="true">
        {icon ??
          (tone === "success" ? (
            <Check size={18} />
          ) : (
            <AlertCircle size={18} />
          ))}
      </span>
      <div className="notice-content">{children}</div>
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
    const input = ref.current?.querySelector(
      'input:not([type="hidden"]),textarea,select,button.custom-select-trigger'
    );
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
  const [closing, setClosing] = useState(false);
  const timer = useRef<number | null>(null);

  function requestClose() {
    if (closing) return;
    setClosing(true);
    timer.current = window.setTimeout(() => {
      onClose();
    }, 150);
  }

  useEffect(() => {
    const dialog = ref.current;
    const previous = document.activeElement as HTMLElement | null;
    dialog?.showModal();
    return () => {
      if (timer.current !== null) window.clearTimeout(timer.current);
      dialog?.close();
      previous?.focus();
    };
  }, []);

  return (
    <dialog
      ref={ref}
      className={`modal ${closing ? "is-closing" : ""}`}
      aria-label={title}
      onCancel={(event) => {
        event.preventDefault();
        requestClose();
      }}
      onClick={(event) => {
        const dialog = ref.current;
        if (!dialog || event.target !== dialog) return;
        const rect = dialog.getBoundingClientRect();
        const inside =
          event.clientX >= rect.left &&
          event.clientX <= rect.right &&
          event.clientY >= rect.top &&
          event.clientY <= rect.bottom;
        if (!inside) requestClose();
      }}
    >
      <div className="modal-head">
        <h2>{title}</h2>
        <button
          className="icon-button"
          onClick={requestClose}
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
          (copied ? "已复制到剪贴板。" : "请立即保存，关闭后将无法再次查看。")}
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
export interface SelectOption {
  value: string;
  label: string;
  hint?: string;
}

export function CustomSelect({
  name,
  value,
  defaultValue = "",
  options,
  onChange,
  placeholder = "请选择",
  disabled = false,
  ariaLabel,
}: {
  name?: string;
  value?: string;
  defaultValue?: string;
  options: SelectOption[];
  onChange?: (value: string) => void;
  placeholder?: string;
  disabled?: boolean;
  ariaLabel?: string;
}) {
  const isControlled = value !== undefined;
  const [internal, setInternal] = useState(defaultValue);
  const current = isControlled ? value : internal;
  const [open, setOpen] = useState(false);
  const [activeIndex, setActiveIndex] = useState(-1);
  const rootRef = useRef<HTMLDivElement>(null);
  const listId = useId();

  const selectedOption = options.find((opt) => opt.value === current);

  useEffect(() => {
    if (!open) return;
    function onPointerDown(event: MouseEvent) {
      if (!rootRef.current?.contains(event.target as Node)) {
        setOpen(false);
      }
    }
    function onKeyDown(event: KeyboardEvent) {
      if (event.key !== "Escape") return;
      const root = rootRef.current;
      if (root?.contains(event.target as Node)) {
        // Dismiss the list without cancelling its enclosing dialog.
        event.preventDefault();
        root
          .querySelector<HTMLButtonElement>(".custom-select-trigger")
          ?.focus();
      }
      setOpen(false);
    }
    document.addEventListener("mousedown", onPointerDown);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("mousedown", onPointerDown);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [open]);

  function selectValue(next: string) {
    if (!isControlled) setInternal(next);
    onChange?.(next);
    setOpen(false);
  }

  function handleTriggerKeyDown(event: ReactKeyboardEvent<HTMLButtonElement>) {
    if (disabled) return;
    if (event.key === "ArrowDown" || event.key === "ArrowUp") {
      event.preventDefault();
      if (!open) {
        const idx = Math.max(
          0,
          options.findIndex((o) => o.value === current)
        );
        setActiveIndex(idx);
        setOpen(true);
      } else {
        setActiveIndex((prev) => {
          const delta = event.key === "ArrowDown" ? 1 : -1;
          return (prev + delta + options.length) % options.length;
        });
      }
    } else if (event.key === "Enter" || event.key === " ") {
      event.preventDefault();
      if (open && activeIndex >= 0 && options[activeIndex]) {
        selectValue(options[activeIndex].value);
      } else {
        const idx = Math.max(
          0,
          options.findIndex((o) => o.value === current)
        );
        setActiveIndex(idx);
        setOpen((prev) => !prev);
      }
    }
  }

  return (
    <div
      ref={rootRef}
      className={`custom-select select-none ${open ? "is-open" : ""}`}
    >
      {name && <input type="hidden" name={name} value={current} />}
      <button
        type="button"
        className="custom-select-trigger"
        disabled={disabled}
        aria-haspopup="listbox"
        aria-expanded={open}
        aria-controls={listId}
        aria-label={ariaLabel}
        onClick={() => {
          if (disabled) return;
          if (!open) {
            setActiveIndex(
              Math.max(
                0,
                options.findIndex((o) => o.value === current)
              )
            );
          }
          setOpen((prev) => !prev);
        }}
        onKeyDown={handleTriggerKeyDown}
      >
        <span>{selectedOption ? selectedOption.label : placeholder}</span>
        <ChevronDown size={15} className="custom-select-chevron" />
      </button>
      {open && (
        <ul
          id={listId}
          role="listbox"
          className="custom-select-menu"
          aria-label={ariaLabel}
        >
          {options.map((option, index) => {
            const selected = option.value === current;
            const active = index === activeIndex;
            return (
              <li key={option.value} role="option" aria-selected={selected}>
                <button
                  type="button"
                  className={`custom-select-option ${
                    selected ? "is-selected" : ""
                  } ${active ? "is-active" : ""}`}
                  onMouseEnter={() => setActiveIndex(index)}
                  onClick={() => selectValue(option.value)}
                >
                  <span className="custom-select-option-text">
                    <span>{option.label}</span>
                    {option.hint && <small>{option.hint}</small>}
                  </span>
                  {selected && <Check size={14} />}
                </button>
              </li>
            );
          })}
        </ul>
      )}
    </div>
  );
}

export function Skeleton({
  width = "100%",
  height = 16,
  className = "",
}: {
  width?: string | number;
  height?: string | number;
  className?: string;
}) {
  return (
    <span
      className={`skeleton ${className}`}
      style={{ width, height }}
      aria-hidden="true"
    />
  );
}

export function BackendSelect({
  value,
  disabled = false,
}: {
  value?: string;
  disabled?: boolean;
}) {
  const state = useLoad(() => api.storageOptions());
  if (state.loading) return <Loading label="正在检查可用存储…" />;
  if (state.error || !state.data)
    return <ErrorBox error={state.error} retry={state.reload} />;
  const options = state.data.backends.map((backend) => ({
    value: backend,
    label: backendNames[backend] ?? backend,
  }));
  return (
    <CustomSelect
      name="backend"
      defaultValue={
        value && options.some((item) => item.value === value)
          ? value
          : state.data.default_storage
      }
      options={options}
      ariaLabel="存储后端"
      disabled={disabled}
    />
  );
}
