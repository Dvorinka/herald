import { Check } from "lucide-react";
import { cn } from "cn";

export interface CheckboxProps {
  id?: string;
  checked: boolean;
  onCheckedChange: (checked: boolean) => void;
  disabled?: boolean;
  className?: string;
  "aria-label"?: string;
  "data-testid"?: string;
}

/** Own accessible monochrome checkbox button (zero native <input type="checkbox">). */
export function Checkbox({
  id,
  checked,
  onCheckedChange,
  disabled = false,
  className,
  "aria-label": ariaLabel,
  "data-testid": testId,
}: CheckboxProps) {
  return (
    <button
      id={id}
      type="button"
      role="checkbox"
      aria-checked={checked}
      aria-label={ariaLabel}
      disabled={disabled}
      data-testid={testId}
      data-slot="checkbox"
      onClick={() => {
        if (!disabled) onCheckedChange(!checked);
      }}
      className={cn(
        "inline-grid size-5 shrink-0 place-items-center rounded-[7px] border-[1.5px] border-border-strong bg-bg text-fg-inverse transition-[background-color,border-color] duration-120 outline-none focus-visible:ring-2 focus-visible:ring-fg/30 disabled:cursor-not-allowed disabled:opacity-50",
        checked && "border-bg-inverse bg-bg-inverse",
        className,
      )}
    >
      {checked && <Check size={12} strokeWidth={3} aria-hidden="true" />}
    </button>
  );
}
