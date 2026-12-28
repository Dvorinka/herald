import * as React from "react"
import { Input as InputPrimitive } from "@base-ui/react/input"
import { cn } from "cn"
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
  return (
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
}

export { Input }
