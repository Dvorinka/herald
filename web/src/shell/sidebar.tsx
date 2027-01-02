import { Check, ChevronsUpDown, KeyRound, LogOut, Search } from "lucide-react";
import { useState } from "react";
import { LayoutGroup, m } from "motion/react";
import { Link, useLocation, useNavigate } from "react-router";

import { useApiKeys } from "@/api/queries/api-keys";
import { useLogout, useMe } from "@/api/queries/auth";
import { useDomains } from "@/api/queries/domains";
import { useInboundList } from "@/api/queries/inbound";
import { useOrganizationDetails, useOrganizations } from "@/api/queries/organizations";
import { useHealth } from "@/api/queries/stats";
import { useUIPrefs } from "@/lib/theme";
import { useWebhookEndpoints } from "@/api/queries/webhooks";

import { Blazon, Glyph, Kbd, Mark } from "@/components/brand/marks";
import { ChangelogDialog } from "@/components/changelog-dialog";
import { SecurityDialog } from "@/components/security-dialog";
import { Button } from "@/components/ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuGroup, DropdownMenuItem, DropdownMenuLabel, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { formatNumber, formatVersion } from "@/lib/format";
import { t, tn, tText, useLocale } from "@/lib/i18n";
import { modeSuffix, useMode } from "@/lib/mode";
import { springLayout } from "@/lib/motion";
import { setupSteps } from "@/lib/setup-checklist";
import { useProject } from "@/lib/project";

import { activeNavKey, navGroups } from "./nav";
import { prefetchRoute } from "@/router";
import { useShell } from "./shell-context";

function ProjectSwitcher() {
  useLocale();
  const slug = useProject();
  const me = useMe();
  const projects = me.data?.projects ?? [];
  const orgDetails = useOrganizationDetails(projects.length >= 2);
  const navigate = useNavigate();
  // Orgs sit above projects: group the switcher by organization when the
  // details name any grouping; ungrouped projects keep their own group.
  const details = orgDetails.data ?? [];
  const groupedIds = new Set(details.flatMap((d) => d.projects.map((p) => p.id)));
  const orgGroups = details
    .map((d) => ({ label: d.name, items: projects.filter((p) => d.projects.some((g) => g.id === p.id)) }))
    .filter((g) => g.items.length > 0);
  const ungrouped = projects.filter((p) => !groupedIds.has(p.id));
  const item = (p: (typeof projects)[number]) => (
    <DropdownMenuItem key={p.slug} onClick={() => void navigate(`/p/${p.slug}/overview`)} className="gap-3 py-2">
      <Blazon name={p.name} />
      <span className="min-w-0 flex-1">
        <span className="block truncate font-medium">{p.name}</span>
        <span className="block text-xs text-fg-subtle"><span className="capitalize">{tText(p.role)}</span>, {tn(p.domains, "{count} domain")}</span>
      </span>
      {p.slug === slug && <Check size={16} aria-hidden="true" />}
    </DropdownMenuItem>
  );
  const current = projects.find((p) => p.slug === slug);
  const name = current?.name ?? slug;
  const sub = current ? tn(current.domains, "{count} domain") : "";
  const head = (
    <>
      <Blazon name={name} />
      <span className="min-w-0 flex-1 text-left">
        <span className="proj-name block truncate">{name}</span>
        <span className="proj-sub block truncate">{sub}</span>
      </span>
    </>
  );
  if (projects.length < 2) return <div className="proj" data-testid="project">{head}</div>;
  return (
    <DropdownMenu>
      <DropdownMenuTrigger className="proj w-[calc(100%-24px)] border-0 bg-transparent" data-testid="project">
        {head}
        <ChevronsUpDown size={16} className="text-fg-subtle" />
      </DropdownMenuTrigger>
      <DropdownMenuContent align="start" className="w-72">
        {orgGroups.length === 0 ? (
          <DropdownMenuGroup>
            <DropdownMenuLabel>{t("Projects")}</DropdownMenuLabel>
            {projects.map(item)}
          </DropdownMenuGroup>
        ) : (
          <>
            {orgGroups.map((g, i) => (
              <div key={g.label}>
                {i > 0 && <DropdownMenuSeparator />}
                <DropdownMenuGroup>
                  <DropdownMenuLabel>{g.label}</DropdownMenuLabel>
                  {g.items.map(item)}
                </DropdownMenuGroup>
              </div>
            ))}
            {ungrouped.length > 0 && (
              <>
                <DropdownMenuSeparator />
                <DropdownMenuGroup>
                  <DropdownMenuLabel>{t("No organization")}</DropdownMenuLabel>
                  {ungrouped.map(item)}
                </DropdownMenuGroup>
              </>
            )}
          </>
        )}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

function InboundCount() {
  useLocale();
  const failedInbound = useInboundList({ status: "failed" });
  const n = failedInbound.data?.pages[0]?.data.length ?? 0;
  return n > 0 ? <span className="count"><Mark status="failed" label={tn(n, "{count} failed message")} />{n}</span> : null;
}

function WebhooksCount() {
  useLocale();
  const hooks = useWebhookEndpoints();
  const n = hooks.data?.data.filter((e) => e.status === "failing").length ?? 0;
  return n > 0 ? <span className="count"><Mark status="failing" label={tn(n, "{count} failing")} />{n}</span> : null;
}

function DomainsCount() {
  useLocale();
  const domains = useDomains();
  // ui.md 1.1: domains not verified (pending or failing), as the Overview
  // attention list and the Domains screen's first-unverified pick them.
  const n = domains.data?.data.filter((d) => d.status !== "verified").length ?? 0;
  return n > 0 ? (
    <span className="count" data-testid="domains-counter">
      <Mark status="pending" label={tn(n, "{count} not verified")} />
      {n}
    </span>
  ) : null;
}

function NavCounter({ k }: { k: string }) {
  if (k === "overview") return <SetupCounter />;
  if (k === "emails") return <InboundCount />;
  if (k === "webhooks") return <WebhooksCount />;
  if (k === "domains") return <DomainsCount />;
  return null;
}

// ui.md 4.1 step 4: while setup is unfinished, the Overview item carries the
// number of steps left, derived with the same inputs as the Overview
// checklist (#90). One component, so the four list queries mount once in the
// shell (react-query dedupes them against the Overview's own hooks).
function SetupCounter() {
  useLocale();
  const project = useProject();
  const domains = useDomains();
  const apiKeys = useApiKeys();
  const endpoints = useWebhookEndpoints();
  const inbound = useInboundList();
  const steps = setupSteps(project, {
    domains: domains.data?.data,
    apiKeys: apiKeys.isError ? null : apiKeys.data?.data,
    endpoints: endpoints.data?.data,
    inboundReceived: inbound.data?.pages[0]?.data.length,
  });
  const left = steps?.filter((s) => !s.done).length ?? 0;
  if (left === 0) return null;
  return (
    <span className="count" data-testid="setup-counter">
      <Mark status="pending" label={tn(left, "{count} setup step left")} />
      {left}
    </span>
  );
}

function Health({ onNavigate, onOpenChangelog }: { onNavigate?: () => void; onOpenChangelog: () => void }) {
  useLocale();
  const h = useHealth();
  const project = useProject();
  const navigate = useNavigate();
  if (!h.data) return <div className="health"><span className="subtle">{t("Checking workers")}</span></div>;
  const { status, version, workers, queue_depth, oldest_job_seconds } = h.data;
  const word = status === "healthy" ? t("Workers healthy") : status === "degraded" ? t("Workers degraded") : t("Workers down");
  const ver = formatVersion(version);
  return (
    <div className="health-row">
      <Tooltip>
        <TooltipTrigger
          render={
            <button
              type="button"
              className="health"
              data-testid="health"
              onClick={() => {
                onNavigate?.();
                void navigate(`/p/${project}/settings?tab=sovereignty`);
              }}
            />
          }
        >
          <Mark status={status} label="" />
          <span>{word}</span>
        </TooltipTrigger>
        <TooltipContent side="right">
          {t("{running} of {total} workers running. {queued} jobs queued, oldest {oldest} s. herald {version}.", { running: formatNumber(workers.running), total: formatNumber(workers.total), queued: formatNumber(queue_depth), oldest: formatNumber(oldest_job_seconds), version: ver })}
        </TooltipContent>
      </Tooltip>
      <button
        type="button"
        className="health-version"
        data-testid="version-changelog-trigger"
        aria-label={t("Release changelog ({version})", { version: ver })}
        title={t("View release changelog")}
        onClick={onOpenChangelog}
      >
        <Glyph className="size-3.5 shrink-0" />
        <span>{ver}</span>
      </button>
    </div>
  );
}

export function Sidebar({ onNavigate }: { onNavigate?: () => void }) {
  useLocale();
  const project = useProject();
  const me = useMe();
  const orgs = useOrganizations();
  const logout = useLogout();
  const navigate = useNavigate();
  const location = useLocation();
  const { openPalette } = useShell();
  const user = me.data?.user;
  const role = me.data?.projects.find((p) => p.slug === project)?.role;
  const [securityOpen, setSecurityOpen] = useState(false);
  const [changelogOpen, setChangelogOpen] = useState(false);
  const [customizingNav, setCustomizingNav] = useState(false);
  const [showHiddenNav, setShowHiddenNav] = useState(false);
  const { prefs, update: updatePrefs } = useUIPrefs();
  const pinnedKeys = prefs.pinned_nav ?? [];
  const hiddenKeys = prefs.hidden_nav ?? [];
  const h = useHealth();
  const mode = useMode();
  const showInstance = (me.data?.projects.length ?? 0) > 1 || (orgs.data?.organizations.length ?? 0) > 0;
  const groups = navGroups(showInstance);
  const allItems = groups.flatMap((g) => g.items);
  const pinnedItems = pinnedKeys.map((k) => allItems.find((it) => it.key === k)).filter((it): it is NonNullable<typeof it> => Boolean(it));
  const prefix = `/p/${project}/`;
  const relPath = location.pathname.startsWith(prefix) ? location.pathname.slice(prefix.length).replace(/\/+$/, "") : "";
  const activeKey = activeNavKey(relPath, groups);
  const togglePin = (key: string) => {
    const next = pinnedKeys.includes(key) ? pinnedKeys.filter((k) => k !== key) : [...pinnedKeys, key];
    updatePrefs({ pinned_nav: next });
  };
  const toggleHide = (key: string) => {
    const next = hiddenKeys.includes(key) ? hiddenKeys.filter((k) => k !== key) : [...hiddenKeys, key];
    updatePrefs({ hidden_nav: next });
  };
  return (
    <LayoutGroup id={onNavigate ? "sheet" : "rail"}>
    <nav className="sidebar sable h-full" aria-label={t("Main")}>
      <ProjectSwitcher />
      <button type="button" className="jump" onClick={openPalette} data-testid="jump">
        <Search size={16} />
        <span className="lbl">{t("Search or jump to")}</span>
        <Kbd>Ctrl K</Kbd>
      </button>
      <div className="nav">
        {pinnedItems.length > 0 && (
          <div className="nav-group" data-testid="nav-pinned-group">
            <div className="nav-label">{t("Pinned")}</div>
            {pinnedItems.filter((it) => it.key !== "sandbox" || mode === "test").map((it) => {
              const isNavActive = activeKey === it.key;
              return (
                <Link
                  key={`pin-${it.key}`}
                  to={`/p/${project}/${it.path}${modeSuffix(mode)}`}
                  className={isNavActive ? "nav-item active" : "nav-item"}
                  aria-current={isNavActive ? "page" : undefined}
                  onClick={onNavigate}
                  data-testid={`nav-pin-${it.key}`}
                >
                  <it.icon size={17} strokeWidth={1.5} />
                  <span>{tText(it.label)}</span>
                </Link>
              );
            })}
          </div>
        )}
        {groups.map((g, gi) => {
          const visibleItems = g.items.filter((it) => {
            if (it.key === "sandbox" && mode !== "test") return false;
            if (!showHiddenNav && hiddenKeys.includes(it.key) && activeKey !== it.key) return false;
            return true;
          });
          if (visibleItems.length === 0) return null;
          return (
          <div className={g.key === "utility" ? "nav-group utility" : "nav-group"} key={g.label ?? gi}>
            {g.label && <div className="nav-label">{tText(g.label)}</div>}
            {visibleItems.map((it) => {
              const isNavActive = activeKey === it.key;
              return (
              <Link
                key={it.key}
                to={`/p/${project}/${it.path}${modeSuffix(mode)}`}
                className={isNavActive ? "nav-item active" : "nav-item"}
                aria-current={isNavActive ? "page" : undefined}
                onClick={onNavigate}
                onMouseEnter={() => prefetchRoute(it.path)}
                onFocus={() => prefetchRoute(it.path)}
                data-testid={`nav-${it.key}`}
              >
                <>
                  {isNavActive && <m.span layoutId="nav-pennant" className="pennant" transition={springLayout} />}
                  <it.icon size={17} strokeWidth={1.5} />
                  <span>{tText(it.label)}</span>
                  <NavCounter k={it.key} />
                  {it.hotkey && <span className="hint"><Kbd>G {it.hotkey.toUpperCase()}</Kbd></span>}
                </>
              </Link>
              );
            })}
          </div>
          );
        })}
        <div className="flex items-center gap-2 px-3 text-2xs text-fg-subtle">
          <button type="button" className="inline-flex min-h-6 items-center px-1 hover:text-fg" onClick={() => setCustomizingNav((v) => !v)} data-testid="sidebar-customize">
            {customizingNav ? t("Done") : t("Customize")}
          </button>
          {hiddenKeys.length > 0 && !customizingNav && (
            <button type="button" className="inline-flex min-h-6 items-center px-1 hover:text-fg" onClick={() => setShowHiddenNav((v) => !v)}>
              {showHiddenNav ? t("Hide hidden") : t("Show hidden ({count})", { count: formatNumber(hiddenKeys.length) })}
            </button>
          )}
        </div>
        {customizingNav && (
          <div className="mx-3 mb-2 grid gap-1 rounded-lg border border-border bg-bg-sunken p-2 text-xs" data-testid="sidebar-customize-panel">
            {allItems.filter((it) => it.key !== "overview" && it.key !== "settings").map((it) => {
              const pinned = pinnedKeys.includes(it.key);
              const hidden = hiddenKeys.includes(it.key);
              return (
                <div key={it.key} className="flex items-center justify-between gap-1">
                  <span className="truncate">{tText(it.label)}</span>
                  <div className="flex shrink-0 gap-1">
                    <button type="button" className={pinned ? "underline" : "text-fg-subtle"} onClick={() => togglePin(it.key)}>
                      {pinned ? t("Unpin") : t("Pin")}
                    </button>
                    <button type="button" className={hidden ? "underline" : "text-fg-subtle"} onClick={() => toggleHide(it.key)}>
                      {hidden ? t("Show") : t("Hide")}
                    </button>
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </div>
      <div className="side-foot">
        <Health onNavigate={onNavigate} onOpenChangelog={() => setChangelogOpen(true)} />
        {user && (
          <div className="me">
            <span className="avatar">{user.name.split(" ").map((s) => s[0]).join("").slice(0, 2)}</span>
            <span className="min-w-0 flex-1">
              <span className="me-name block truncate" title={user.name}>{user.name}</span>
              {role && <span className="role block truncate capitalize">{tText(role)}</span>}
            </span>
            <Button
              variant="ghost"
              size="icon-sm"
              aria-label={t("Security settings")}
              title={t("Security settings")}
              data-testid="security-open"
              onClick={() => setSecurityOpen(true)}
            >
              <KeyRound size={15} />
            </Button>
            <Button
              variant="ghost"
              size="icon-sm"
              aria-label={t("Sign out")}
              title={t("Sign out")}
              data-testid="sign-out"
              disabled={logout.isPending}
              onClick={() => logout.mutate(undefined, { onSuccess: () => void navigate("/login", { replace: true }) })}
            >
              <LogOut size={15} />
            </Button>
          </div>
        )}
      </div>
      <SecurityDialog open={securityOpen} onOpenChange={setSecurityOpen} />
      <ChangelogDialog open={changelogOpen} onOpenChange={setChangelogOpen} currentVersion={h.data?.version} />
    </nav>
    </LayoutGroup>
  );
}
