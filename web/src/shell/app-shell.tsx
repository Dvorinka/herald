import { Menu, Moon, Rows3, Search, Sun } from "lucide-react";
import { lazy, Suspense, useEffect, useMemo, useState } from "react";
import { Link, Navigate, Outlet, useLocation, useNavigate, useParams, useSearchParams } from "react-router";

import { Kbd } from "@/components/brand/marks";
import { useMe } from "@/api/queries/auth";
import { Seg } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Sheet, SheetContent, SheetTitle } from "@/components/ui/sheet";
import { Skeleton } from "@/components/ui/skeleton";
import { LocaleSwitcher } from "@/components/locale-switcher";
import { authGate } from "@/lib/auth";
import { setDisplayTimeZone } from "@/lib/format";
import { t, tText, useLocale } from "@/lib/i18n";
import { modeSuffix, useMode, type Mode } from "@/lib/mode";
import { ProjectContext } from "@/lib/project";
import { hydratePreferences, useDensity, useTheme } from "@/lib/theme";

import { ALL_NAV } from "./nav";
import { HubBar } from "./hub-bar";
import { ShellContext } from "./shell-context";
import { Sidebar } from "./sidebar";

// Kept out of the first paint, then fetched a moment after it so Ctrl K
// never waits on the network.
const loadPalette = () => import("./palette");
const loadSendTest = () => import("./send-test-dialog");
const Palette = lazy(() => loadPalette().then((m) => ({ default: m.Palette })));
const SendTestDialog = lazy(() => loadSendTest().then((m) => ({ default: m.SendTestDialog })));

function resolveNav(pathname: string) {
  const parts = pathname.split("/");
  const project = parts[2] ?? "";
  const rest = parts.slice(3).filter(Boolean).join("/");
  const matched = ALL_NAV
    .filter((n) => rest === n.path || rest.startsWith(n.path + "/"))
    .toSorted((a, b) => b.path.length - a.path.length)[0];
  const section = matched?.path ?? (parts[3] ?? "");
  const tail = matched ? rest.slice(matched.path.length + 1) : (parts[4] ?? "");
  return { project, section, tail, nav: matched };
}

function Crumbs() {
  useLocale();
  const { pathname } = useLocation();
  const mode = useMode();
  const { project, section, tail, nav } = resolveNav(pathname);
  const label = nav ? tText(nav.label) : "";
  return (
    <nav className="crumbs min-w-0 hide-sm" aria-label={t("Breadcrumb")}>
      {tail ? (
        <>
          <Link to={`/p/${project}/${section}${modeSuffix(mode)}`} className="hide-sm">{label}</Link>
          <span className="sep" aria-hidden="true">/</span>
          <span aria-current="page" className={/^(new|[\w-]+\/edit)$/.test(tail) ? "trunc" : "mono trunc"}>{tail === "new" ? t("New") : tail.endsWith("/edit") ? t("Edit") : decodeURIComponent(tail)}</span>
        </>
      ) : (
        <span aria-current="page">{label}</span>
      )}
    </nav>
  );
}

/** Live/Test switch (ui.md section 1.3): traffic selection lives in the URL. */
function ModeSwitch() {
  useLocale();
  const mode = useMode();
  const [params] = useSearchParams();
  const navigate = useNavigate();
  const location = useLocation();
  const { project = "" } = useParams();
  const setMode = (next: Mode) => {
    const search = new URLSearchParams(params);
    if (next === "test") search.set("mode", "test");
    else search.delete("mode");
    const qs = search.toString();
    // The sandbox exists only in Test; leaving it for Live lands on Emails.
    if (next === "live" && location.pathname.endsWith("/sandbox")) {
      void navigate(`/p/${project}/emails${qs ? `?${qs}` : ""}`, { replace: true });
      return;
    }
    void navigate(`${location.pathname}${qs ? `?${qs}` : ""}`, { replace: true });
  };
  return (
    <Seg
      label={t("Traffic mode")}
      value={mode}
      onChange={setMode}
      options={[
        { value: "live", label: t("Live") },
        { value: "test", label: t("Test") },
      ]}
    />
  );
}

function isTyping(target: EventTarget | null) {
  return target instanceof HTMLElement && (target.isContentEditable || ["INPUT", "TEXTAREA", "SELECT"].includes(target.tagName));
}

const SHORTCUT_GROUPS: { title: string; rows: { keys: string[]; action: string }[] }[] = [
  {
    title: "Global",
    rows: [
      { keys: ["Ctrl", "K"], action: "Command palette (Ctrl K / Cmd K)" },
      { keys: ["?"], action: "This sheet" },
    ],
  },
  {
    title: "Lists",
    rows: [
      { keys: ["/"], action: "Focus the list filter field, where the list has one" },
      { keys: ["J", "K"], action: "Next / previous row in a list" },
      { keys: ["Enter"], action: "Open the selected row" },
      { keys: ["R"], action: "Refresh a list; on Emails and Inbound it inserts held arrivals" },
    ],
  },
  {
    title: "Detail pages",
    rows: [
      { keys: ["[", "]"], action: "Previous / next item on a detail page" },
      { keys: ["Esc"], action: "Back to the list from a detail page, row still selected" },
      { keys: ["C", "I"], action: "Copy the id of the current item" },
    ],
  },
];

export function AppShell() {
  const locale = useLocale();
  const me = useMe();
  const { project = "" } = useParams();
  const [palette, setPalette] = useState(false);
  const [shortcuts, setShortcuts] = useState(false);
  const [sendTest, setSendTest] = useState(false);
  const [menu, setMenu] = useState(false);
  const { toggle, resolved } = useTheme();
  const { density, toggle: toggleDensity } = useDensity();

  // Apply the signed-in user's server preferences (theme, density, time zone) once.
  useEffect(() => {
    void hydratePreferences().then(setDisplayTimeZone);
  }, []);
  const navigate = useNavigate();
  const location = useLocation();
  const mode = useMode();

  // Ctrl/Cmd K opens the palette; G then a letter jumps to a screen.
  useEffect(() => {
    let g = 0;
    const onKey = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "k") {
        e.preventDefault();
        setPalette((o) => !o);
        return;
      }
      if (e.ctrlKey || e.metaKey || e.altKey || isTyping(e.target)) return;
      if (e.target instanceof HTMLElement && e.target.closest("[role='dialog']")) return;
      if (e.key === "?") {
        e.preventDefault();
        setShortcuts((o) => !o);
        return;
      }
      if (e.key === "g") {
        g = Date.now();
        return;
      }
      if (Date.now() - g < 1200) {
        const n = ALL_NAV.find((x) => x.hotkey !== "" && x.hotkey === e.key.toLowerCase());
        if (n) void navigate(`/p/${project}/${n.path}${modeSuffix(mode)}`);
        g = 0;
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [navigate, project, mode]);

  // Send test is prefetched while the shell settles; the palette stays off
  // the network until someone actually opens it.
  useEffect(() => {
    const timer = window.setTimeout(() => void loadSendTest(), 1200);
    return () => window.clearTimeout(timer);
  }, []);

  // A new page starts at the top, and the tab title names the screen (2.4.2).
  useEffect(() => {
    document.querySelector("main")?.scrollTo({ top: 0 });
    const { section, tail, nav } = resolveNav(location.pathname);
    const navLabel = nav ? tText(nav.label) : "";
    const detailTitle = (s: string): string | undefined => {
      switch (s) {
        case "emails": return t("Email");
        case "inbound": return t("Inbound message");
        case "broadcasts": return t("Broadcast");
        case "triggers": return t("Trigger");
        case "webhooks": return t("Webhook");
        case "domains": return t("Domain");
        case "providers": return t("Provider");
        case "providers/inbound": return t("Inbound source");
        case "templates": return t("Template");
        case "organizations": return t("Organization");
        case "segments": return t("Segment");
        case "verifications": return t("Verification");
        case "playground": return t("Playground");
        case "voice": return t("Voice call");
        case "voice/senders": return t("Voice senders");
        case "voice/inbound": return t("Inbound voice calls");
        case "sms/conversations": return t("SMS conversations");
        case "sms/senders": return t("SMS senders");
        case "sms/templates": return t("SMS templates");
        case "sms/broadcasts": return t("SMS broadcasts");
        case "projects": return t("Project");
        default: return undefined;
      }
    };
    const named = tail ? (section === "broadcasts" && tail === "new" ? t("New broadcast") : (detailTitle(section) ?? navLabel)) : navLabel;
    document.title = named ? `${named} · herald` : "herald";
    // oxlint-disable-next-line react/exhaustive-effect-dependencies -- locale re-runs the title effect; t/tText read module state, not the variable
  }, [location.pathname, locale]);

  // Once mounted, a dialog stays mounted so it can animate closed.
  const [mounted, setMounted] = useState({ palette: false, sendTest: false });
  if ((palette && !mounted.palette) || (sendTest && !mounted.sendTest)) {
    setMounted({ palette: mounted.palette || palette, sendTest: mounted.sendTest || sendTest });
  }

  const actions = useMemo(() => ({ openPalette: () => setPalette(true), openSendTest: () => setSendTest(true) }), []);

  // Signed out (or no users yet): the auth pages, back to this path afterwards.
  const gate = authGate(me.error);
  if (gate) {
    const dest = gate === "bootstrap" ? "/bootstrap" : "/login";
    return <Navigate to={`${dest}?next=${encodeURIComponent(location.pathname + location.search)}`} replace />;
  }

  return (
    <ProjectContext.Provider value={project}>
      <ShellContext.Provider value={actions}>
        <a className="skip-link" href="#main">{t("Skip to content")}</a>
        <div className="app">
          <Sidebar />
          <div className="main-col">
            <header className="topbar">
              <Button variant="ghost" size="icon" className="menu-btn hidden max-[760px]:inline-flex" aria-label={t("Open navigation")} onClick={() => setMenu(true)}>
                <Menu />
              </Button>
              <Crumbs />
              <div className="topbar-actions">
                <ModeSwitch />
                <Button variant="ghost" size="icon" aria-label={t("Search or jump to")} onClick={() => setPalette(true)}>
                  <Search />
                </Button>
                <Button variant="ghost" size="icon" className="hide-sm" aria-label={density === "compact" ? t("Switch to comfortable density") : t("Switch to compact density")} onClick={toggleDensity} data-testid="density-toggle">
                  <Rows3 />
                </Button>
                <Button variant="ghost" size="icon" aria-label={resolved === "dark" ? t("Switch to light theme") : t("Switch to dark theme")} onClick={toggle} data-testid="theme-toggle">
                  {resolved === "dark" ? <Sun /> : <Moon />}
                </Button>
                <LocaleSwitcher />
              </div>
            </header>
            {mode === "test" && <div className="test-band" data-testid="test-band" />}
            <main className="main" id="main" tabIndex={-1}>
              <HubBar relPath={location.pathname.startsWith(`/p/${project}/`) ? location.pathname.slice(`/p/${project}/`.length) : ""} />
              <div className="main-inner">
                <Suspense fallback={<Skeleton className="h-40 w-full rounded-[20px]" />}>
                  <Outlet />
                </Suspense>
              </div>
            </main>
          </div>
        </div>
        <Sheet open={menu} onOpenChange={setMenu}>
          <SheetContent side="left" className="w-[280px] p-0">
            <SheetTitle className="sr-only">{t("Navigation")}</SheetTitle>
            <div className="sheet-nav h-full">
              {menu && <Sidebar onNavigate={() => setMenu(false)} />}
            </div>
          </SheetContent>
        </Sheet>
        <Dialog open={shortcuts} onOpenChange={setShortcuts}>
          <DialogContent className="max-h-[calc(100dvh-2rem)] gap-5 overflow-y-auto rounded-[20px] p-6 sm:max-w-lg">
            <div data-testid="shortcuts-sheet">
              <DialogHeader>
                <DialogTitle className="text-lg font-semibold">{t("Keyboard shortcuts")}</DialogTitle>
                <DialogDescription>{t("Single-letter shortcuts are off while typing in a field.")}</DialogDescription>
              </DialogHeader>
              <div className="mt-4 grid gap-4 sm:grid-cols-2">
                {SHORTCUT_GROUPS.map((group) => (
                  <section key={group.title} aria-label={tText(group.title)}>
                    <h3 className="mb-2 text-xs font-medium uppercase tracking-wide text-fg-subtle">{tText(group.title)}</h3>
                    <dl className="grid gap-2 text-sm">
                      {group.rows.map((s) => (
                        <div key={s.action} className="flex items-baseline justify-between gap-4">
                          <dt className="min-w-0">{tText(s.action)}</dt>
                          <dd className="flex shrink-0 gap-1">
                            {s.keys.map((k) => <Kbd key={k}>{k}</Kbd>)}
                          </dd>
                        </div>
                      ))}
                    </dl>
                  </section>
                ))}
              </div>
              <section className="mt-5" aria-label={t("Go to a screen")}>
                <h3 className="mb-2 text-xs font-medium uppercase tracking-wide text-fg-subtle">{t("Go to a screen")}</h3>
                <div className="grid gap-1.5 text-sm sm:grid-cols-2">
                  {ALL_NAV.filter((n) => n.hotkey !== "").map((n) => (
                    <div key={n.key} className="flex items-center justify-between gap-3 rounded-md px-1.5 py-1 hover:bg-bg-hover" data-testid={`shortcut-g-${n.hotkey}`}>
                      <span className="min-w-0 truncate">{tText(n.label)}</span>
                      <span className="flex shrink-0 gap-1"><Kbd>G</Kbd><Kbd>{n.hotkey.toUpperCase()}</Kbd></span>
                    </div>
                  ))}
                </div>
                <p className="mt-2 text-xs text-fg-subtle">{t("Press G, then the letter. The chord resets after 1.2 seconds.")}</p>
              </section>
              <DialogFooter showCloseButton className="mx-0 mb-0 mt-4 rounded-none border-0 bg-transparent p-0" />
            </div>
          </DialogContent>
        </Dialog>
        <Suspense fallback={null}>
          {mounted.palette && <Palette open={palette} onOpenChange={setPalette} onSendTest={() => setSendTest(true)} />}
          {mounted.sendTest && <SendTestDialog open={sendTest} onOpenChange={setSendTest} />}
        </Suspense>
      </ShellContext.Provider>
    </ProjectContext.Provider>
  );
}
