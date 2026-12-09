import { StrictMode } from "react";
import { createRoot } from "react-dom/client";

import { QuietTrumpet } from "@/components/brand/marks";

import "./site.css";

const home = import.meta.env.BASE_URL;

function NotFound() {
  return (
    <main className="lost">
      <QuietTrumpet />
      <h1>Nothing was announced here</h1>
      <p>This address does not exist on herald&apos;s site. The page you want is probably on the front page or in the docs.</p>
      <div className="ctas">
        <a className="btn btn-call" href={home}>
          <span>Go to the front page</span>
        </a>
        <a className="btn btn-line" href="https://github.com/Dvorinka/herald">
          <span>View on GitHub</span>
        </a>
      </div>
    </main>
  );
}

const root = document.getElementById("root");
if (root) {
  createRoot(root).render(
    <StrictMode>
      <NotFound />
    </StrictMode>,
  );
}
