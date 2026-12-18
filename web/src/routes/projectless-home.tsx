import { useState } from "react";
import { Navigate } from "react-router";

import { useLogout, useMe } from "@/api/queries";
import { Glyph } from "@/components/brand/marks";
import { ErrorState, Loading, PageHead } from "@/components/common";
import { FirstKeyCard, FirstProjectForm } from "@/components/first-project-form";
import { LocaleSwitcher } from "@/components/locale-switcher";
import { Button } from "@/components/ui/button";
import { authGate } from "@/lib/auth";
import { t, tText, useLocale } from "@/lib/i18n";
import { ALL_NAV } from "@/shell/nav";

/** The dashboard for a signed-in account with no project yet: visible and
 *  browsable, never a trap. Creating a project (or being invited to one)
 *  is what opens the project screens; until then this page says so plainly
 *  and offers the same first-project form as the setup step. */
export default function ProjectlessHome() {
  useLocale();
  const me = useMe();
  const logout = useLogout();
  const [firstKey, setFirstKey] = useState<string | null>(null);

  const gate = authGate(me.error);
  if (gate === "bootstrap") return <Navigate to="/bootstrap" replace />;
  if (gate === "login") return <Navigate to="/login" replace />;
  if (me.isError) return <div className="mx-auto max-w-xl p-10"><ErrorState error={me.error} retry={() => void me.refetch()} /></div>;
  if (!me.data) return <div className="p-10"><Loading /></div>;
  const first = me.data.projects[0];
  if (first && !firstKey) return <Navigate to={`/p/${first.slug}/overview`} replace />;

  return (
    <div className="mx-auto w-full max-w-4xl px-5 py-8" data-testid="projectless-home">
      <header className="flex items-center gap-3">
        <Glyph className="size-8" />
        <span className="text-lg font-semibold">herald</span>
        <span className="flex-1" />
        <LocaleSwitcher />
        <Button
          variant="secondary"
          size="sm"
          disabled={logout.isPending}
          onClick={() => logout.mutate()}
          data-testid="projectless-sign-out"
        >
          {t("Sign out")}
        </Button>
      </header>
      <div className="mt-10">
        <PageHead
          title={t("No project yet")}
          sub={t("Create a project to unlock mail, domains, keys and the rest of the dashboard. It starts with one admin API key.")}
        />
      </div>
      <div className="mt-8 grid gap-10 md:grid-cols-2">
        {firstKey ? (
          <FirstKeyCard apiKey={firstKey} onDone={() => setFirstKey(null)} />
        ) : (
          <div className="max-w-md">
            <FirstProjectForm onCreated={setFirstKey} />
          </div>
        )}
        <section aria-label={t("No project yet")}>
          <h2 className="text-base font-semibold">{t("What a project unlocks")}</h2>
          <ul className="mt-4 grid gap-2.5 text-sm text-fg-muted">
            {ALL_NAV.filter((n) => n.key !== "sandbox").map((n) => (
              <li key={n.key} className="flex items-center gap-2.5">
                <n.icon size={15} aria-hidden="true" />
                <span>{tText(n.label)}</span>
              </li>
            ))}
          </ul>
        </section>
      </div>
    </div>
  );
}
