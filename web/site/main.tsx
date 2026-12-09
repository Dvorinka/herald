import { StrictMode } from "react";
import { createRoot, hydrateRoot } from "react-dom/client";

import "./site.css";
import { Site } from "./landing";

// The production build prerenders the page into #root (see vite.site.config.ts),
// so the browser hydrates it; the dev server starts empty and renders.
const root = document.getElementById("root");
const app = (
  <StrictMode>
    <Site />
  </StrictMode>
);
if (root?.hasChildNodes()) hydrateRoot(root, app);
else if (root) createRoot(root).render(app);
