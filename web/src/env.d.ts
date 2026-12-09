import "react";

declare module "react" {
  // Custom properties (--hue, --d, flex weights) in style props.
  interface CSSProperties {
    [key: `--${string}`]: string | number | undefined;
  }
}
