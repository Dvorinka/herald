import { useEffect, useRef, type ReactNode } from "react";

import { Call } from "@/components/brand/call";
import { LocaleSwitcher } from "@/components/locale-switcher";
import { Glyph } from "@/components/brand/marks";
import { t, useLocale } from "@/lib/i18n";

/** Full-screen shell for the unauthenticated pages (login, bootstrap): the setup wizard's ink rail, without the steps. */
export function AuthShell({ title, sub, children }: { title: string; sub: string; children: ReactNode }) {
  useLocale();
  const bell = useRef<SVGSVGElement>(null);
  useEffect(() => {
    document.title = title;
  }, [title]);
  return (
    <div className="ob" data-testid="auth">
      <aside className="ob-rail" aria-label="herald">
        <div className="ob-call">
          <Call bell={bell} mode="still" wave={26} spread={0.62} clear={20} />
          <Glyph ref={bell} className="glyph" />
        </div>
        <div className="intro">
          <h2>{title}</h2>
          <p>{sub}</p>
        </div>
        <div className="rail-foot"><span>{t("Every step is a public API call.")}</span></div>
      </aside>
      <main className="ob-main">
        <div className="ob-mhead">
          <Glyph className="size-8" />
          <span>{title}</span>
        </div>
        <div className="ob-inner"><div className="mb-4 flex justify-end"><LocaleSwitcher /></div>{children}</div>
      </main>
    </div>
  );
}
