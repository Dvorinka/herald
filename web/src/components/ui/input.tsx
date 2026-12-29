import * as React from "react"
import { Input as InputPrimitive } from "@base-ui/react/input"
import { cn } from "cn"
import { ChevronDown, ChevronUp } from "lucide-react"
import { DateField, DateTimeField, TimeField } from "./date-time-field"

type DateValueEvent = { target: { value: string } }
type DateInputProps = Omit<React.ComponentProps<"input">, "type" | "onChange" | "value" | "defaultValue"> & {
  value?: string
  defaultValue?: string
  onChange?: (event: DateValueEvent) => void
}

function Input({ className, type, ...props }: React.ComponentProps<"input">) {
  if (type === "date" || type === "datetime-local" || type === "time") {
    // SAFETY: The branch narrows type to a custom date/time picker and callers pass string date values.
    const fieldProps = props as DateInputProps
    if (type === "datetime-local") {
      return <DateTimeField {...fieldProps} className={className} />
    }
    if (type === "time") {
      return <TimeField {...fieldProps} className={className} />
    }
    return <DateField {...fieldProps} className={className} />
  }
  const field = (
    <InputPrimitive
      type={type}
      data-slot="input"
      className={cn(
        "h-10 w-full min-w-0 rounded-md border border-border-strong bg-bg px-3 text-md text-fg transition-[border-color] duration-[120ms] outline-none placeholder:text-fg-subtle focus-visible:border-fg disabled:cursor-not-allowed disabled:opacity-50 aria-invalid:border-gules",
        className
      )}
      {...props}
    />
  )
  if (type !== "number") return field
  return (
    <span className="stepper">
      {field}
      <span className="stepper-keys">
        <button type="button" tabIndex={-1} aria-label="Increase value" disabled={props.disabled} onClick={(e) => step(e.currentTarget, 1)}><ChevronUp aria-hidden="true" /></button>
        <button type="button" tabIndex={-1} aria-label="Decrease value" disabled={props.disabled} onClick={(e) => step(e.currentTarget, -1)}><ChevronDown aria-hidden="true" /></button>
      </span>
    </span>
  )
}

/** The arrow keys do the same from the keyboard, so these stay out of the tab order. */
function step(button: HTMLButtonElement, by: 1 | -1) {
  const input = button.closest(".stepper")?.querySelector("input")
  if (!input) return
  if (by > 0) input.stepUp()
  else input.stepDown()
  input.dispatchEvent(new Event("input", { bubbles: true }))
}

export { Input }
