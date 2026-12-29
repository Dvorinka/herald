import { Toaster as Sonner, type ToasterProps } from "sonner"

import { useTheme } from "@/lib/theme"

const Toaster = (props: ToasterProps) => {
  const { resolved } = useTheme()
  return (
    <Sonner
      theme={resolved}
      position="top-center"
      offset={{ top: 12 }}
      style={{
        "--normal-bg": "var(--bg-raised)",
        "--normal-text": "var(--fg)",
        "--normal-border": "var(--border)",
        "--border-radius": "var(--radius-lg)",
      } satisfies Record<`--${string}`, string>}
      {...props}
    />
  )
}

export { Toaster }
