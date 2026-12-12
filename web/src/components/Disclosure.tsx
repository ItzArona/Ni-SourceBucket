import { useId, useState, type ReactNode } from "react";
import { ChevronDown } from "lucide-react";

export function Disclosure({
  title,
  children,
  className = "",
  defaultOpen = false,
}: {
  title: string;
  children: ReactNode;
  className?: string;
  defaultOpen?: boolean;
}) {
  const id = useId();
  const [open, setOpen] = useState(defaultOpen);

  return (
    <section className={`disclosure ${className}`} data-open={open}>
      <button
        id={`${id}-trigger`}
        type="button"
        className="disclosure-trigger"
        aria-expanded={open}
        aria-controls={`${id}-panel`}
        onClick={() => setOpen((current) => !current)}
      >
        <span>{title}</span>
        <ChevronDown className="disclosure-chevron" size={16} aria-hidden="true" />
      </button>
      <div
        id={`${id}-panel`}
        className="disclosure-region"
        role="region"
        aria-labelledby={`${id}-trigger`}
        aria-hidden={!open}
        inert={!open}
      >
        <div className="disclosure-clip">
          <div className="disclosure-content">{children}</div>
        </div>
      </div>
    </section>
  );
}
