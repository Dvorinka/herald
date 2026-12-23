import { useEffect, useRef, type ReactNode } from "react";

import { Check } from "lucide-react";

import { Call } from "@/components/brand/call";
import { LocaleSwitcher } from "@/components/locale-switcher";
import { Glyph } from "@/components/brand/marks";
import { t, useLocale } from "@/lib/i18n";

export interface AuthStep { t: string; d?: string | undefined }

/** Full-screen shell for the unauthenticated pages (login, bootstrap): the setup wizard's ink rail, extended with the same steps when the page is step one of the journey. */
export function AuthShell({ title, sub, children, steps, current = 0 }: { title: string; sub: string; children: ReactNode; steps?: AuthStep[]; current?: number }) {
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
        {steps && (
          <ol className="steps">
            {steps.map((s, i) => (
              <li key={s.t} className={`step ${i < current ? "done" : i === current ? "current" : "upcoming"}`} aria-current={i === current ? "step" : undefined}>
                <span className="num">{i < current ? <Check aria-label={t("Done")} /> : i + 1}</span>
                <div className="min-w-0">
                  <div className="t">{s.t}</div>
                  {s.d && <div className="d truncate">{s.d}</div>}
                </div>
              </li>
            ))}
          </ol>
        )}
        <div className="rail-foot"><span>{t("Every step is a public API call.")}</span></div>
      </aside>
      <main className="ob-main">
        <div className="ob-mhead">
          <Glyph className="size-8" />
          {steps ? (
            <>
              <span>{t("Step {page} of {total}", { page: current + 1, total: steps.length })}</span>
              <span className="meter" aria-hidden="true">{steps.map((s, i) => <i key={s.t} className={i <= current ? "on" : ""} />)}</span>
            </>
          ) : (
            <span>{title}</span>
          )}
        </div>
        <div className="ob-inner">
          {steps && <div className="ob-count">{t("Step {page} of {total}", { page: current + 1, total: steps.length })}</div>}
          <div className="mb-4 flex justify-end"><LocaleSwitcher /></div>{children}
        </div>
      </main>
    </div>
  );
}
