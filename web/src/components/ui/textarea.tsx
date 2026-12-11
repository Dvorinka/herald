import * as React from "react"
import { cn } from "cn"

function Textarea({ className, ...props }: React.ComponentProps<"textarea">) {
  return (
    <textarea
      data-slot="textarea"
      className={cn(
        "w-full min-w-0 rounded-md border border-border-strong bg-bg px-3 py-2 text-md text-fg transition-[border-color] duration-[120ms] outline-none placeholder:text-fg-subtle focus-visible:border-fg disabled:cursor-not-allowed disabled:opacity-50 aria-invalid:border-gules",
        className
      )}
      {...props}
    />
  )
}

export { Textarea }
