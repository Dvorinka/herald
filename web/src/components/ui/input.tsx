import * as React from "react"
import { Input as InputPrimitive } from "@base-ui/react/input"
import { cn } from "cn"

function Input({ className, type, ...props }: React.ComponentProps<"input">) {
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
