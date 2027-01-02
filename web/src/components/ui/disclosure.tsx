import { useState, type ReactNode } from "react";
import { ChevronRight } from "lucide-react";
import { cn } from "cn";

export interface DisclosureProps {
  summary: ReactNode;
  children: ReactNode;
  defaultOpen?: boolean;
  className?: string;
  summaryClassName?: string;
  testId?: string;
}

/** Own accessible disclosure panel replacing native <details>/<summary>. */
export function Disclosure({
  summary,
  children,
  defaultOpen = false,
  className,
  summaryClassName,
  testId,
}: DisclosureProps) {
  const [open, setOpen] = useState(defaultOpen);
  return (
    <div className={cn("disclosure", className)} data-open={open || undefined} data-testid={testId}>
      <button
        type="button"
        aria-expanded={open}
        onClick={() => setOpen((prev) => !prev)}
        className={cn(
          "flex w-full items-center gap-2 text-left text-sm font-medium outline-none focus-visible:ring-2 focus-visible:ring-fg/30",
          summaryClassName,
        )}
      >
        <ChevronRight
          size={14}
          aria-hidden="true"
          className={cn("shrink-0 text-fg-subtle transition-transform duration-150", open && "rotate-90")}
        />
        <span className="min-w-0 flex-1">{summary}</span>
      </button>
      {open && <div className="disclosure-body mt-2">{children}</div>}
    </div>
  );
}
