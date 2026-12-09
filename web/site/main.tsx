import { MotionConfig } from "motion/react";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";

import "./site.css";
import { Landing } from "./landing";

const root = document.getElementById("root");
if (root) {
  createRoot(root).render(
    <StrictMode>
      <MotionConfig reducedMotion="user">
        <Landing />
      </MotionConfig>
    </StrictMode>,
  );
}
