import * as React from "react";
import { createPortal } from "react-dom";
import { CalendarDays, ChevronLeft, ChevronRight, Clock } from "lucide-react";
import { cn } from "cn";
import { Select } from "./select";

function pad2(n: number): string {
  return String(n).padStart(2, "0");
}

function isoDate(d: Date): string {
  return `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}`;
}

function parseIsoDate(value: string): Date | null {
  const m = /^(\d{4})-(\d{2})-(\d{2})/.exec(value);
  if (!m) return null;
  const d = new Date(Number(m[1]), Number(m[2]) - 1, Number(m[3]));
  return Number.isNaN(d.getTime()) ? null : d;
}

function splitDate(value: string) {
  const [datePart = "", timePart = ""] = value.split("T");
  return { date: parseIsoDate(datePart) ? datePart : "", time: /^\d{2}:\d{2}/.test(timePart) ? timePart.slice(0, 5) : "" };
}

function formatDisplayDate(value: string, withTime: boolean): string | null {
  if (withTime) {
    const { date, time } = splitDate(value);
    if (!date) return null;
    const d = parseIsoDate(date);
    if (!d) return null;
    const label = d.toLocaleDateString(undefined, { year: "numeric", month: "short", day: "numeric" });
    return time ? `${label}, ${time}` : label;
  }
  const d = parseIsoDate(value);
  if (!d) return null;
  return d.toLocaleDateString(undefined, { year: "numeric", month: "short", day: "numeric" });
}

function buildMonthGrid(year: number, month: number): Date[] {
  const first = new Date(year, month, 1);
  const start = new Date(year, month, 1 - first.getDay());
  const days: Date[] = [];
  for (let i = 0; i < 42; i++) {
    days.push(new Date(start.getFullYear(), start.getMonth(), start.getDate() + i));
  }
  return days;
}

function useFixedMenuPosition(open: boolean, triggerRef: React.RefObject<HTMLButtonElement | null>, height: number) {
  const [style, setStyle] = React.useState<React.CSSProperties>({});
  React.useEffect(() => {
    if (!open) return;
    const update = () => {
      const el = triggerRef.current;
      if (!el) return;
      const rect = el.getBoundingClientRect();
      const width = Math.min(292, window.innerWidth - 16);
      const spaceBelow = window.innerHeight - rect.bottom - 12;
      const spaceAbove = rect.top - 12;
      const openAbove = spaceBelow < height && spaceAbove > spaceBelow;
      setStyle({
        left: Math.max(8, Math.min(rect.left, window.innerWidth - width - 8)),
        top: openAbove ? Math.max(8, rect.top - height - 6) : rect.bottom + 6,
        width,
      });
    };
    update();
    window.addEventListener("resize", update);
    window.addEventListener("scroll", update, true);
    return () => {
      window.removeEventListener("resize", update);
      window.removeEventListener("scroll", update, true);
    };
  }, [open, triggerRef, height]);
  return style;
}

function useDismiss(
  open: boolean,
  triggerRef: React.RefObject<HTMLButtonElement | null>,
  menuRef: React.RefObject<HTMLDivElement | null>,
  onClose: () => void,
) {
  React.useEffect(() => {
    if (!open) return;
    const onPointer = (event: PointerEvent) => {
      if (!(event.target instanceof Node)) return;
      if (triggerRef.current?.contains(event.target) || menuRef.current?.contains(event.target)) return;
      onClose();
    };
    const onKey = (event: KeyboardEvent) => {
      if (event.key === "Escape" && event.target === document.body) {
        event.preventDefault();
        onClose();
        triggerRef.current?.focus();
      }
    };
    window.addEventListener("pointerdown", onPointer, true);
    window.addEventListener("keydown", onKey);
    return () => {
      window.removeEventListener("pointerdown", onPointer, true);
      window.removeEventListener("keydown", onKey);
    };
  }, [open, triggerRef, menuRef, onClose]);
}

type FieldChangeEvent = { target: { value: string; name?: string }; currentTarget: { value: string } };

interface PickerSharedProps {
  id?: string;
  name?: string;
  value?: string;
  defaultValue?: string;
  onChange?: (event: FieldChangeEvent) => void;
  className?: string;
  required?: boolean;
  disabled?: boolean;
  "aria-label"?: string;
  "data-testid"?: string;
}

function useFieldValue({ value, defaultValue, onChange, name }: PickerSharedProps) {
  const [internal, setInternal] = React.useState(defaultValue ?? "");
  const controlled = value !== undefined;
  const current = controlled ? value : internal;
  const update = (next: string) => {
    if (!controlled) setInternal(next);
    onChange?.({ target: { value: next, name }, currentTarget: { value: next } });
  };
  return { current, update };
}

const CALENDAR_MONTHS = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];

function CalendarPopup({
  current,
  onSelect,
  viewYear,
  viewMonth,
  setViewYear,
  setViewMonth,
  menuRef,
  menuId,
  style,
  footer,
}: {
  current: string;
  onSelect: (iso: string) => void;
  viewYear: number;
  viewMonth: number;
  setViewYear: (n: number) => void;
  setViewMonth: (n: number) => void;
  menuRef: React.RefObject<HTMLDivElement | null>;
  menuId: string;
  style: React.CSSProperties;
  footer?: React.ReactNode;
}) {
  const days = buildMonthGrid(viewYear, viewMonth);
  const datePart = splitDate(current).date;
  return (
    <div
      ref={menuRef}
      id={menuId}
      role="dialog"
      aria-label="Choose date"
      className="fixed z-[120] rounded-md border border-border-strong bg-bg p-3 text-fg shadow-lg"
      style={style}
    >
      <div className="mb-2 flex items-center justify-between gap-2">
        <button
          type="button"
          className="grid size-7 place-items-center rounded-sm text-fg-muted hover:bg-bg-hover hover:text-fg"
          aria-label="Previous month"
          onClick={() => {
            const d = new Date(viewYear, viewMonth - 1, 1);
            setViewYear(d.getFullYear());
            setViewMonth(d.getMonth());
          }}
        >
          <ChevronLeft className="size-4" aria-hidden="true" />
        </button>
        <span className="text-[13px] font-semibold">
          {CALENDAR_MONTHS[viewMonth]} {viewYear}
        </span>
        <button
          type="button"
          className="grid size-7 place-items-center rounded-sm text-fg-muted hover:bg-bg-hover hover:text-fg"
          aria-label="Next month"
          onClick={() => {
            const d = new Date(viewYear, viewMonth + 1, 1);
            setViewYear(d.getFullYear());
            setViewMonth(d.getMonth());
          }}
        >
          <ChevronRight className="size-4" aria-hidden="true" />
        </button>
      </div>
      <div className="mb-1 grid grid-cols-7 gap-0.5 text-center text-[10.5px] font-medium uppercase tracking-wide text-fg-subtle" aria-hidden="true">
        {["Su", "Mo", "Tu", "We", "Th", "Fr", "Sa"].map((d) => (
          <span key={d}>{d}</span>
        ))}
      </div>
      <div className="grid grid-cols-7 gap-0.5" role="grid">
        {days.map((d) => {
          const iso = isoDate(d);
          const selected = iso === datePart;
          const outside = d.getMonth() !== viewMonth;
          return (
            <button
              key={iso}
              type="button"
              role="gridcell"
              aria-selected={selected}
              className={cn(
                "h-8 rounded-sm text-xs font-medium tabular-nums text-fg transition-colors hover:bg-bg-hover",
                outside && "text-fg-subtle opacity-60",
                selected && "bg-bg-inverse text-fg-inverse hover:bg-bg-inverse",
              )}
              onClick={() => onSelect(iso)}
            >
              {d.getDate()}
            </button>
          );
        })}
      </div>
      {footer}
    </div>
  );
}

export function DateField({
  value,
  defaultValue,
  onChange,
  className,
  required,
  disabled,
  id,
  name,
  "aria-label": ariaLabel,
  "data-testid": testId,
}: PickerSharedProps) {
  const { current, update } = useFieldValue({ value, defaultValue, onChange, name });
  const parsed = parseIsoDate(current);
  const [open, setOpen] = React.useState(false);
  const [viewYear, setViewYear] = React.useState(() => (parsed ?? new Date()).getFullYear());
  const [viewMonth, setViewMonth] = React.useState(() => (parsed ?? new Date()).getMonth());
  const triggerRef = React.useRef<HTMLButtonElement>(null);
  const menuRef = React.useRef<HTMLDivElement>(null);
  const menuId = React.useId();
  const style = useFixedMenuPosition(open, triggerRef, 330);
  const close = () => setOpen(false);
  useDismiss(open, triggerRef, menuRef, close);
  const openMenu = () => {
    const base = parseIsoDate(current) ?? new Date();
    setViewYear(base.getFullYear());
    setViewMonth(base.getMonth());
    setOpen(true);
  };
  const display = formatDisplayDate(current, false);
  return (
    <span className="contents">
      {name && <input type="hidden" name={name} value={current} readOnly />}
      <button
        type="button"
        ref={triggerRef}
        id={id}
        data-slot="date-field"
        className={cn(
          "flex h-10 w-full min-w-0 items-center justify-between gap-2 rounded-md border border-border-strong bg-bg px-3 text-left text-md text-fg outline-none transition-[border-color] duration-[120ms] focus-visible:border-fg disabled:cursor-not-allowed disabled:opacity-50",
          className,
        )}
        aria-haspopup="dialog"
        aria-expanded={open}
        aria-label={ariaLabel}
        data-required={required ? "true" : undefined}
        disabled={disabled}
        data-testid={testId}
        onClick={() => {
          if (open) setOpen(false);
          else openMenu();
        }}
      >
        <span className={cn("truncate", !display && "text-fg-subtle")}>{display ?? "Pick a date"}</span>
        <CalendarDays className="size-4 shrink-0 text-fg-subtle" aria-hidden="true" />
      </button>
      {open &&
        createPortal(
          <CalendarPopup
            current={current}
            onSelect={(iso) => {
              update(iso);
              setOpen(false);
              triggerRef.current?.focus();
            }}
            viewYear={viewYear}
            viewMonth={viewMonth}
            setViewYear={setViewYear}
            setViewMonth={setViewMonth}
            menuRef={menuRef}
            menuId={menuId}
            style={style}
            footer={
              <div className="mt-2 flex items-center justify-between border-t border-border pt-2">
                <button
                  type="button"
                  className="text-xs font-medium text-fg-muted underline underline-offset-2 hover:text-fg"
                  onClick={() => {
                    update(isoDate(new Date()));
                    setOpen(false);
                    triggerRef.current?.focus();
                  }}
                >
                  Today
                </button>
                <button
                  type="button"
                  className="text-xs font-medium text-fg-muted underline underline-offset-2 hover:text-fg"
                  onClick={() => {
                    update("");
                    setOpen(false);
                    triggerRef.current?.focus();
                  }}
                >
                  Clear
                </button>
              </div>
            }
          />,
          document.body,
        )}
    </span>
  );
}

const HOURS = Array.from({ length: 24 }, (_, i) => pad2(i));
const MINUTES = Array.from({ length: 60 }, (_, i) => pad2(i));

function TimeSelects({ time, onChange }: { time: string; onChange: (next: string) => void }) {
  const [hour = "", minute = ""] = time.split(":");
  const selectedHour = /^\d{2}$/.test(hour) ? hour : "09";
  const selectedMinute = /^\d{2}$/.test(minute) ? minute : "00";
  return (
    <div className="flex items-center gap-2">
      <Select
        aria-label="Hour"
        className="h-8 rounded-sm border border-border-strong bg-bg px-2 text-xs"
        value={selectedHour}
        onChange={(e) => onChange(`${e.target.value}:${selectedMinute}`)}
      >
        {HOURS.map((h) => (
          <option key={h} value={h}>
            {h}
          </option>
        ))}
      </Select>
      <span className="text-fg-subtle">:</span>
      <Select
        aria-label="Minute"
        className="h-8 rounded-sm border border-border-strong bg-bg px-2 text-xs"
        value={selectedMinute}
        onChange={(e) => onChange(`${selectedHour}:${e.target.value}`)}
      >
        {MINUTES.map((m) => (
          <option key={m} value={m}>
            {m}
          </option>
        ))}
      </Select>
    </div>
  );
}

export function DateTimeField({
  value,
  defaultValue,
  onChange,
  className,
  required,
  disabled,
  id,
  name,
  "aria-label": ariaLabel,
  "data-testid": testId,
}: PickerSharedProps) {
  const { current, update } = useFieldValue({ value, defaultValue, onChange, name });
  const { date, time } = splitDate(current);
  const parsed = parseIsoDate(date);
  const [open, setOpen] = React.useState(false);
  const [viewYear, setViewYear] = React.useState(() => (parsed ?? new Date()).getFullYear());
  const [viewMonth, setViewMonth] = React.useState(() => (parsed ?? new Date()).getMonth());
  const triggerRef = React.useRef<HTMLButtonElement>(null);
  const menuRef = React.useRef<HTMLDivElement>(null);
  const menuId = React.useId();
  const style = useFixedMenuPosition(open, triggerRef, 390);
  const close = () => setOpen(false);
  useDismiss(open, triggerRef, menuRef, close);
  const openMenu = () => {
    const base = parseIsoDate(date) ?? new Date();
    setViewYear(base.getFullYear());
    setViewMonth(base.getMonth());
    setOpen(true);
  };
  const display = formatDisplayDate(current, true);
  const dateLabel = date ? formatDisplayDate(date, false) : "Pick a date";
  return (
    <span className="contents">
      {name && <input type="hidden" name={name} value={current} readOnly />}
      <button
        type="button"
        ref={triggerRef}
        id={id}
        data-slot="date-field"
        className={cn(
          "flex h-10 w-full min-w-0 items-center justify-between gap-2 rounded-md border border-border-strong bg-bg px-3 text-left text-md text-fg outline-none transition-[border-color] duration-[120ms] focus-visible:border-fg disabled:cursor-not-allowed disabled:opacity-50",
          className,
        )}
        aria-haspopup="dialog"
        aria-expanded={open}
        aria-label={ariaLabel}
        data-required={required ? "true" : undefined}
        disabled={disabled}
        data-testid={testId}
        onClick={() => {
          if (open) setOpen(false);
          else openMenu();
        }}
      >
        <span className={cn("truncate", !display && "text-fg-subtle")}>{display ?? "Pick date and time"}</span>
        <CalendarDays className="size-4 shrink-0 text-fg-subtle" aria-hidden="true" />
      </button>
      {open &&
        createPortal(
          <CalendarPopup
            current={date}
            onSelect={(iso) => update(`${iso}T${time || "09:00"}`)}
            viewYear={viewYear}
            viewMonth={viewMonth}
            setViewYear={setViewYear}
            setViewMonth={setViewMonth}
            menuRef={menuRef}
            menuId={menuId}
            style={style}
            footer={
              <div className="mt-2 grid gap-2 border-t border-border pt-2">
                <div className="flex items-center justify-between gap-2">
                  <span className="inline-flex items-center gap-1 text-xs text-fg-muted">
                    <Clock className="size-3.5" aria-hidden="true" />
                    {dateLabel}
                  </span>
                  <TimeSelects time={time || "09:00"} onChange={(next) => update(`${date || isoDate(new Date())}T${next}`)} />
                </div>
                <div className="flex items-center justify-between">
                  <button
                    type="button"
                    className="text-xs font-medium text-fg-muted underline underline-offset-2 hover:text-fg"
                    onClick={() => {
                      update("");
                      setOpen(false);
                      triggerRef.current?.focus();
                    }}
                  >
                    Clear
                  </button>
                  <button
                    type="button"
                    className="rounded-full border border-border-strong bg-bg px-3 py-1 text-xs font-medium text-fg hover:bg-bg-hover"
                    onClick={() => {
                      if (!date) {
                        const now = new Date();
                        update(`${isoDate(now)}T${time || `${pad2(now.getHours())}:${pad2(now.getMinutes())}`}`);
                      } else if (!time) {
                        update(`${date}T09:00`);
                      }
                      setOpen(false);
                      triggerRef.current?.focus();
                    }}
                  >
                    Done
                  </button>
                </div>
              </div>
            }
          />,
          document.body,
        )}
    </span>
  );
}

export function TimeField({
  value,
  defaultValue,
  onChange,
  className,
  required,
  disabled,
  id,
  name,
  "aria-label": ariaLabel,
  "data-testid": testId,
}: PickerSharedProps) {
  const { current, update } = useFieldValue({ value, defaultValue, onChange, name });
  const [open, setOpen] = React.useState(false);
  const triggerRef = React.useRef<HTMLButtonElement>(null);
  const menuRef = React.useRef<HTMLDivElement>(null);
  const menuId = React.useId();
  const style = useFixedMenuPosition(open, triggerRef, 150);
  const close = () => setOpen(false);
  useDismiss(open, triggerRef, menuRef, close);
  const time = /^\d{2}:\d{2}/.test(current) ? current.slice(0, 5) : "";
  return (
    <span className="contents">
      {name && <input type="hidden" name={name} value={current} readOnly />}
      <button
        type="button"
        ref={triggerRef}
        id={id}
        data-slot="date-field"
        className={cn(
          "flex h-10 w-full min-w-0 items-center justify-between gap-2 rounded-md border border-border-strong bg-bg px-3 text-left text-md text-fg outline-none transition-[border-color] duration-[120ms] focus-visible:border-fg disabled:cursor-not-allowed disabled:opacity-50",
          className,
        )}
        aria-haspopup="dialog"
        aria-expanded={open}
        aria-label={ariaLabel}
        data-required={required ? "true" : undefined}
        disabled={disabled}
        data-testid={testId}
        onClick={() => setOpen((v) => !v)}
      >
        <span className={cn("truncate", !time && "text-fg-subtle")}>{time || "Pick a time"}</span>
        <Clock className="size-4 shrink-0 text-fg-subtle" aria-hidden="true" />
      </button>
      {open &&
        createPortal(
          <div
            ref={menuRef}
            id={menuId}
            role="dialog"
            aria-label="Choose time"
            className="fixed z-[120] grid gap-2 rounded-md border border-border-strong bg-bg p-3 text-fg shadow-lg"
            style={style}
          >
            <div className="flex items-center justify-between gap-3">
              <span className="text-xs text-fg-muted">Time</span>
              <TimeSelects time={time || "09:00"} onChange={(next) => update(next)} />
            </div>
            <div className="flex items-center justify-between border-t border-border pt-2">
              <button
                type="button"
                className="text-xs font-medium text-fg-muted underline underline-offset-2 hover:text-fg"
                onClick={() => {
                  update("");
                  setOpen(false);
                  triggerRef.current?.focus();
                }}
              >
                Clear
              </button>
              <button
                type="button"
                className="rounded-full border border-border-strong bg-bg px-3 py-1 text-xs font-medium text-fg hover:bg-bg-hover"
                onClick={() => {
                  if (!time) update("09:00");
                  setOpen(false);
                  triggerRef.current?.focus();
                }}
              >
                Done
              </button>
            </div>
          </div>,
          document.body,
        )}
    </span>
  );
}
