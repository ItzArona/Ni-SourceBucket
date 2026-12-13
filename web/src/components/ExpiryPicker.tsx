import { useRef, useState, type KeyboardEvent } from "react";
import {
  ChevronLeft,
  ChevronRight,
  ChevronsLeft,
  ChevronsRight,
} from "lucide-react";
import { Modal } from "../ui";
import "./ExpiryPicker.css";

const weekdays = ["一", "二", "三", "四", "五", "六", "日"];
const pad = (n: number) => String(n).padStart(2, "0");

function localDay(date: Date) {
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(
    date.getDate()
  )}`;
}

export function formatTokenExpiry(seconds: number) {
  if (!seconds) return "永不过期";
  const date = new Date(seconds * 1000);
  return `${localDay(date)} ${pad(date.getHours())}:${pad(date.getMinutes())}`;
}

export function expirySeconds(day: string, hour: string, minute: string) {
  if (!/^\d{1,2}$/.test(hour) || !/^\d{1,2}$/.test(minute)) return null;
  const value = `${day}T${pad(Number(hour))}:${pad(Number(minute))}`;
  const date = new Date(value);
  // Reject normalized dates, including nonexistent local times at a DST change.
  if (
    localDay(date) !== day ||
    date.getHours() !== Number(hour) ||
    date.getMinutes() !== Number(minute)
  ) {
    return null;
  }
  return date.getTime() / 1000;
}

export function ExpiryPicker({
  value,
  onClose,
}: {
  value: number;
  onClose: (seconds: number) => void;
}) {
  const now = new Date();
  const today = localDay(now);
  const initial = value ? new Date(value * 1000) : now;
  const [month, setMonth] = useState(
    () => new Date(initial.getFullYear(), initial.getMonth(), 1)
  );
  const [day, setDay] = useState(value ? localDay(initial) : "");
  const [hour, setHour] = useState(value ? pad(initial.getHours()) : "23");
  const [minute, setMinute] = useState(
    value ? pad(initial.getMinutes()) : "59"
  );
  const [error, setError] = useState("");
  const grid = useRef<HTMLDivElement>(null);
  const year = month.getFullYear();
  const index = month.getMonth();
  const days = new Date(year, index + 1, 0).getDate();
  const offset = (month.getDay() + 6) % 7;
  const currentMonth = new Date(now.getFullYear(), now.getMonth(), 1);
  const first = month.getTime() === currentMonth.getTime() ? now.getDate() : 1;
  const selected = day.startsWith(localDay(month).slice(0, 7))
    ? Number(day.slice(-2))
    : 0;

  function navigate(delta: number) {
    const next = new Date(year, index + delta, 1);
    setMonth(next < currentMonth ? currentMonth : next);
    setError("");
  }

  function moveFocus(event: KeyboardEvent<HTMLButtonElement>, number: number) {
    const steps: Record<string, number> = {
      ArrowLeft: -1,
      ArrowRight: 1,
      ArrowUp: -7,
      ArrowDown: 7,
    };
    const step = steps[event.key];
    if (!step) return;
    event.preventDefault();
    const next = new Date(year, index, number + step);
    if (localDay(next) < today || next.getFullYear() > 9999) return;
    if (next.getMonth() !== index)
      setMonth(new Date(next.getFullYear(), next.getMonth(), 1));
    requestAnimationFrame(() =>
      grid.current
        ?.querySelector<HTMLButtonElement>(`[data-day="${next.getDate()}"]`)
        ?.focus()
    );
  }

  function apply() {
    const seconds = expirySeconds(day, hour, minute);
    if (!day) setError("请选择到期日期。");
    else if (seconds === null)
      setError("请输入有效的本地时间（00:00 至 23:59）。");
    else if (seconds <= Date.now() / 1000) setError("到期时间必须晚于现在。");
    else onClose(seconds);
  }

  return (
    <Modal title="选择到期时间" onClose={() => onClose(value)}>
      <div className="expiry-panel">
        <div className="expiry-nav">
          <button
            type="button"
            className="icon-button"
            aria-label="上一年"
            disabled={year <= now.getFullYear()}
            onClick={() => navigate(-12)}
          >
            <ChevronsLeft size={16} />
          </button>
          <button
            type="button"
            className="icon-button"
            aria-label="上个月"
            disabled={year === now.getFullYear() && index === now.getMonth()}
            onClick={() => navigate(-1)}
          >
            <ChevronLeft size={16} />
          </button>
          <strong aria-live="polite">
            {year} 年 {index + 1} 月
          </strong>
          <button
            type="button"
            className="icon-button"
            aria-label="下个月"
            disabled={year === 9999 && index === 11}
            onClick={() => navigate(1)}
          >
            <ChevronRight size={16} />
          </button>
          <button
            type="button"
            className="icon-button"
            aria-label="下一年"
            disabled={year === 9999}
            onClick={() => navigate(12)}
          >
            <ChevronsRight size={16} />
          </button>
        </div>
        <div className="expiry-grid" ref={grid}>
          {weekdays.map((weekday) => (
            <span key={weekday}>{weekday}</span>
          ))}
          {Array.from({ length: offset }, (_, i) => (
            <span key={`gap-${i}`} />
          ))}
          {Array.from({ length: days }, (_, i) => {
            const number = i + 1;
            const label = localDay(new Date(year, index, number));
            return (
              <button
                type="button"
                key={label}
                data-day={number}
                aria-label={label}
                aria-current={label === today ? "date" : undefined}
                aria-pressed={label === day}
                disabled={label < today}
                tabIndex={number === Math.max(first, selected) ? 0 : -1}
                onKeyDown={(event) => moveFocus(event, number)}
                onClick={() => {
                  setDay(label);
                  setError("");
                }}
              >
                {number}
              </button>
            );
          })}
        </div>
        <div className="expiry-clock">
          <span>
            {day || "请选择日期"}
            <small>本地时间 · 24 小时制</small>
          </span>
          <input
            aria-label="小时"
            inputMode="numeric"
            maxLength={2}
            value={hour}
            onFocus={(event) => event.target.select()}
            onChange={(event) => {
              setHour(event.target.value);
              setError("");
            }}
          />
          <span>:</span>
          <input
            aria-label="分钟"
            inputMode="numeric"
            maxLength={2}
            value={minute}
            onFocus={(event) => event.target.select()}
            onChange={(event) => {
              setMinute(event.target.value);
              setError("");
            }}
          />
        </div>
        {error && <div role="alert">{error}</div>}
        <div className="form-actions">
          <button
            type="button"
            className="button secondary"
            onClick={() => onClose(0)}
          >
            永不过期
          </button>
          <button type="button" className="button primary" onClick={apply}>
            确定
          </button>
        </div>
      </div>
    </Modal>
  );
}
