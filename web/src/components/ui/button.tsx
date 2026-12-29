import { Button as ButtonPrimitive } from "@base-ui/react/button"
import { cva, type VariantProps } from "class-variance-authority"
import { cn } from "cn"

import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip"

// herald buttons: pills, ink primary, 0.96 press. system.md section 13.
const buttonVariants = cva(
  "inline-flex shrink-0 cursor-pointer items-center justify-center gap-2 rounded-full border border-transparent font-medium whitespace-nowrap select-none transition-[background-color,border-color,color,scale] duration-[120ms] ease-out outline-none active:scale-[0.96] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring disabled:pointer-events-none disabled:opacity-45 [&_svg]:pointer-events-none [&_svg]:shrink-0 [&_svg:not([class*='size-'])]:size-4",
  {
    variants: {
      variant: {
        primary: "bg-bg-inverse text-fg-inverse hover:bg-[color-mix(in_oklab,var(--bg-inverse)_86%,var(--bg))]",
        secondary: "border-field-edge bg-bg text-fg shadow-[0_1px_2px_rgb(0_0_0/0.05)] hover:border-border-strong hover:bg-bg-hover",
        ghost: "bg-transparent text-fg-muted hover:bg-bg-hover hover:text-fg",
        danger: "border-field-edge bg-bg text-gules-text hover:bg-bg-hover",
        "on-ink": "border-white/20 bg-transparent text-hero-fg hover:bg-white/8",
      },
      size: {
        sm: "h-[30px] px-3 text-xs",
        default: "h-9 px-4 text-sm",
        lg: "h-11 px-5 text-md",
        icon: "size-9 p-0",
        "icon-sm": "size-[30px] p-0",
      },
    },
    defaultVariants: { variant: "primary", size: "default" },
  }
)

/** An icon-only button says its name in a tooltip; its aria-label is the source. */
function Button({
  className,
  variant,
  size,
  title,
  ...props
}: ButtonPrimitive.Props & VariantProps<typeof buttonVariants>) {
  const tip = size === "icon" || size === "icon-sm" ? (props["aria-label"] ?? title) : undefined
  const button = (
    <ButtonPrimitive
      data-slot="button"
      className={cn(buttonVariants({ variant, size, className }))}
      title={tip ? undefined : title}
      {...props}
    />
  )
  if (!tip) return button
  return (
    <Tooltip>
      <TooltipTrigger render={button} />
      <TooltipContent>{tip}</TooltipContent>
    </Tooltip>
  )
}

export { Button, buttonVariants }
