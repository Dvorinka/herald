import * as React from "react";
import { ChevronDown, ChevronUp } from "lucide-react";
import { cn } from "cn";

import { Input } from "./input";

export interface NumberFieldProps extends Omit<React.ComponentProps<"input">, "type" | "onChange" | "value"> {
  value: string | number;
  onChange: (event: React.ChangeEvent<HTMLInputElement>) => void;
  min?: number | string;
  max?: number | string;
  step?: number | string;
  "data-testid"?: string;
}

/** Own numeric input with keyboard/button steppers and zero native spinner chrome. */
export function NumberField({
  value,
  onChange,
  min,
  max,
  step = 1,
  disabled,
  className,
  ...props
}: NumberFieldProps) {
  const inputRef = React.useRef<HTMLInputElement>(null);
  const stepNum = step === "any" ? 1 : Number(step) || 1;
  const decimal = step === "any" || String(step).includes(".");

  function applyDelta(dir: 1 | -1) {
    if (disabled) return;
    const raw = String(value ?? "").trim();
    const cur = raw === "" ? (min !== undefined ? Number(min) : 0) : Number(raw);
    if (!Number.isFinite(cur)) return;
    let next = cur + dir * stepNum;
    if (min !== undefined && Number.isFinite(Number(min))) next = Math.max(Number(min), next);
    if (max !== undefined && Number.isFinite(Number(max))) next = Math.min(Number(max), next);
    const formatted = decimal ? String(Number(next.toFixed(6))) : String(Math.round(next));
    const el = inputRef.current;
    if (el) {
      const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")?.set;
      setter?.call(el, formatted);
      el.dispatchEvent(new Event("input", { bubbles: true }));
    }
    // SAFETY: onChange callers only read event.target.value on the synthetic change event.
    onChange({ target: { value: formatted }, currentTarget: { value: formatted } } as React.ChangeEvent<HTMLInputElement>);
  }

  return (
    <span className={cn("stepper", className)}>
      <Input
        ref={inputRef}
        type="text"
        inputMode={decimal ? "decimal" : "numeric"}
        value={value}
        onChange={onChange}
        disabled={disabled}
        onKeyDown={(e) => {
          if (e.key === "ArrowUp") {
            e.preventDefault();
            applyDelta(1);
          } else if (e.key === "ArrowDown") {
            e.preventDefault();
            applyDelta(-1);
          }
          props.onKeyDown?.(e);
        }}
        {...props}
      />
      <span className="stepper-keys">
        <button type="button" tabIndex={-1} aria-label="Increase value" disabled={disabled} onClick={() => applyDelta(1)}>
          <ChevronUp aria-hidden="true" />
        </button>
        <button type="button" tabIndex={-1} aria-label="Decrease value" disabled={disabled} onClick={() => applyDelta(-1)}>
          <ChevronDown aria-hidden="true" />
        </button>
      </span>
    </span>
  );
}
