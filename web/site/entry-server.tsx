import { renderToString } from "react-dom/server";

import { Site } from "./landing";

/** The landing page as HTML, written into dist-site/index.html at build time. */
export function render(): string {
  return renderToString(<Site />);
}
