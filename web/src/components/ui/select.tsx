import * as React from "react";
import { createPortal } from "react-dom";
import { Check, ChevronDown } from "lucide-react";
import { cn } from "cn";

export interface SelectChangeEvent {
  target: { value: string; name?: string };
  currentTarget: { value: string };
}

type SelectProps = Omit<
  React.ButtonHTMLAttributes<HTMLButtonElement>,
  "onChange" | "value" | "defaultValue" | "children"
> & {
  value?: string | number | readonly string[];
  defaultValue?: string | number | readonly string[];
  onChange?: (event: SelectChangeEvent) => void;
  children?: React.ReactNode;
  name?: string;
  required?: boolean;
};

interface SelectOption {
  value: string;
  label: React.ReactNode;
  text: string;
  disabled: boolean;
}

function nodeText(node: React.ReactNode): string {
  if (node === null || node === undefined || typeof node === "boolean") return "";
  if (typeof node === "string" || typeof node === "number") return String(node);
  if (Array.isArray(node)) return node.map(nodeText).join("");
  if (React.isValidElement(node)) {
    // SAFETY: React elements always expose props; children is the only field read here.
    const props = node.props as { children?: React.ReactNode };
    return nodeText(props.children);
  }
  return "";
}

function collectOptions(children: React.ReactNode, out: SelectOption[] = []): SelectOption[] {
  React.Children.forEach(children, (child) => {
    if (child === null || child === undefined || typeof child === "boolean") return;
    if (Array.isArray(child)) {
      collectOptions(child, out);
      return;
    }
    if (!React.isValidElement(child)) return;
    if (child.type === React.Fragment || child.type === "optgroup") {
      // SAFETY: Fragment and optgroup elements are only traversed for their option children.
      const groupProps = child.props as { children?: React.ReactNode };
      collectOptions(groupProps.children, out);
      return;
    }
    if (child.type === "option") {
      // SAFETY: Only real <option> elements are read here for their DOM prop values.
      const props = child.props as { value?: unknown; disabled?: boolean; children?: React.ReactNode };
      const label = props.children;
      const value = props.value !== undefined ? String(props.value) : nodeText(label).trim();
      out.push({ value, label, text: nodeText(label).trim(), disabled: Boolean(props.disabled) });
    }
  });
  return out;
}

/**
 * Custom listbox select that keeps the native-like option children and
 * event-shaped onChange API so callers can drop it in without rewrites.
 */
export function Select({
  className,
  children,
  value,
  defaultValue,
  onChange,
  name,
  disabled,
  required,
  id,
  style,
  ...rest
}: SelectProps) {
  const options = React.useMemo(() => collectOptions(children), [children]);
  const [internal, setInternal] = React.useState<string | null>(
    defaultValue !== undefined ? String(defaultValue ?? "") : null,
  );
  const controlled = value !== undefined;
  const current = controlled ? String(value ?? "") : (internal ?? options[0]?.value ?? "");
  const selectedIndex = options.findIndex((o) => o.value === current);
  const [open, setOpen] = React.useState(false);
  const [active, setActive] = React.useState(selectedIndex >= 0 ? selectedIndex : 0);
  const [menuStyle, setMenuStyle] = React.useState<React.CSSProperties>({});
  const triggerRef = React.useRef<HTMLButtonElement>(null);
  const menuRef = React.useRef<HTMLDivElement>(null);
  const menuId = React.useId();
  const selected = selectedIndex >= 0 ? options[selectedIndex] : undefined;

  React.useEffect(() => {
    if (!open) return;
    const update = () => {
      const el = triggerRef.current;
      if (!el) return;
      const r = el.getBoundingClientRect();
      const width = Math.min(Math.max(r.width, 180), window.innerWidth - 16);
      const spaceBelow = window.innerHeight - r.bottom - 12;
      const spaceAbove = r.top - 12;
      const openAbove = spaceBelow < 220 && spaceAbove > spaceBelow;
      const maxHeight = Math.max(120, Math.min(300, openAbove ? spaceAbove : spaceBelow));
      setMenuStyle({
        left: Math.max(8, Math.min(r.left, window.innerWidth - width - 8)),
        top: openAbove ? Math.max(8, r.top - maxHeight - 6) : r.bottom + 6,
        width,
        maxHeight,
      });
    };
    update();
    const onPointer = (event: PointerEvent) => {
      if (!(event.target instanceof Node)) return;
      if (triggerRef.current?.contains(event.target) || menuRef.current?.contains(event.target)) return;
      setOpen(false);
    };
    const onKey = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        event.preventDefault();
        setOpen(false);
        triggerRef.current?.focus();
      }
    };
    window.addEventListener("resize", update);
    window.addEventListener("scroll", update, true);
    window.addEventListener("pointerdown", onPointer, true);
    window.addEventListener("keydown", onKey);
    return () => {
      window.removeEventListener("resize", update);
      window.removeEventListener("scroll", update, true);
      window.removeEventListener("pointerdown", onPointer, true);
      window.removeEventListener("keydown", onKey);
    };
  }, [open]);

  const move = (direction: 1 | -1 | "first" | "last") => {
    if (options.length === 0) return;
    let next = active;
    if (direction === "first") next = 0;
    else if (direction === "last") next = options.length - 1;
    else {
      for (let step = 0; step < options.length; step++) {
        next = (next + direction + options.length) % options.length;
        if (!options[next]?.disabled) break;
      }
    }
    setActive(Math.min(Math.max(next, 0), options.length - 1));
  };

  const commit = (next: string) => {
    if (!controlled) setInternal(next);
    setOpen(false);
    onChange?.({ target: { value: next, name }, currentTarget: { value: next } });
    triggerRef.current?.focus();
  };

  const openMenu = () => {
    setActive(selectedIndex >= 0 ? selectedIndex : 0);
    setOpen(true);
  };

  const onKeyDown = (event: React.KeyboardEvent<HTMLButtonElement>) => {
    if (disabled) return;
    switch (event.key) {
      case "ArrowDown":
        event.preventDefault();
        if (!open) openMenu();
        else move(1);
        break;
      case "ArrowUp":
        event.preventDefault();
        if (!open) openMenu();
        else move(-1);
        break;
      case "Home":
        if (open) {
          event.preventDefault();
          move("first");
        }
        break;
      case "End":
        if (open) {
          event.preventDefault();
          move("last");
        }
        break;
      case "Enter":
      case " ":
        if (open) {
          event.preventDefault();
          const option = options[active];
          if (option && !option.disabled) commit(option.value);
        } else {
          event.preventDefault();
          openMenu();
        }
        break;
      case "Escape":
        if (open) {
          event.preventDefault();
          setOpen(false);
        }
        break;
      case "Tab":
        setOpen(false);
        break;
    }
  };

  return (
    <span className="contents">
      {name && <input type="hidden" name={name} value={current} readOnly />}
      <button
        type="button"
        ref={triggerRef}
        id={id}
        style={style}
        data-value={current}
        className={cn("select-trigger", className)}
        role="combobox"
        aria-haspopup="listbox"
        aria-expanded={open}
        aria-controls={menuId}
        aria-activedescendant={open && options[active] ? `${menuId}-opt-${active}` : undefined}
        data-required={required ? "true" : undefined}
        disabled={disabled}
        onClick={() => {
          if (disabled) return;
          if (open) setOpen(false);
          else openMenu();
        }}
        onKeyDown={onKeyDown}
        {...rest}
      >
        <span className="truncate">{selected ? selected.label : "\u00a0"}</span>
        <ChevronDown
          className={cn("size-4 shrink-0 text-fg-subtle transition-transform", open && "rotate-180")}
          aria-hidden="true"
        />
      </button>
      {open &&
        createPortal(
          <div
            ref={menuRef}
            id={menuId}
            role="listbox"
            aria-label={typeof rest["aria-label"] === "string" ? rest["aria-label"] : undefined}
            className="fixed z-[120] grid gap-0.5 overflow-y-auto rounded-md border border-border-strong bg-bg p-1 text-sm text-fg shadow-lg"
            style={menuStyle}
          >
            {options.map((option, index) => (
              <button
                key={`${option.value}-${index}`}
                type="button"
                id={`${menuId}-opt-${index}`}
                role="option"
                data-value={option.value}
                aria-selected={option.value === current}
                disabled={option.disabled}
                tabIndex={-1}
                className={cn(
                  "flex w-full items-center justify-between gap-2 rounded-sm px-2.5 py-2 text-left text-sm text-fg hover:bg-bg-hover disabled:cursor-not-allowed disabled:opacity-45",
                  index === active && "bg-bg-hover",
                  option.value === current && "font-semibold",
                )}
                onMouseEnter={() => setActive(index)}
                onClick={() => {
                  if (!option.disabled) commit(option.value);
                }}
              >
                <span className="min-w-0 break-words">{option.label}</span>
                {option.value === current && <Check className="size-3.5 shrink-0" aria-hidden="true" />}
              </button>
            ))}
          </div>,
          document.body,
        )}
    </span>
  );
}
