import { ChevronsUpDown, KeyRound, LogOut, Search } from "lucide-react";
import { useState } from "react";
import { LayoutGroup, motion } from "motion/react";
import { NavLink, useNavigate } from "react-router";

import { useApiKeys, useDomains, useHealth, useInboundList, useLogout, useMe, useOrganizationDetails, useWebhookEndpoints } from "@/api/queries";

import { Blazon, Glyph, Kbd, Mark } from "@/components/brand/marks";
import { SecurityDialog } from "@/components/security-dialog";
import { Button } from "@/components/ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuGroup, DropdownMenuItem, DropdownMenuLabel, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { t, useLanguage } from "@/lib/i18n";
import { modeSuffix, useMode } from "@/lib/mode";
import { springLayout } from "@/lib/motion";
import { setupSteps } from "@/lib/setup-checklist";
import { useProject } from "@/lib/project";

import { NAV } from "./nav";
import { useShell } from "./shell-context";

function ProjectSwitcher() {
  const slug = useProject();
  const me = useMe();
  const orgDetails = useOrganizationDetails();
  const navigate = useNavigate();
  const projects = me.data?.projects ?? [];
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
      <span className="flex-1">{p.name}</span>
      <span className="text-xs text-fg-subtle capitalize">{p.role}</span><span className="text-xs text-fg-subtle">{p.created_at.slice(0, 10)}</span>
    </DropdownMenuItem>
  );
  const current = projects.find((p) => p.slug === slug);
  const name = current?.name ?? slug;
  const sub = current ? `${current.domains} ${current.domains === 1 ? t("common.domain") : t("common.domains")}` : "";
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
      <DropdownMenuContent align="start" className="min-w-60">
        {orgGroups.length === 0 ? (
          <DropdownMenuGroup>
            <DropdownMenuLabel>{t("common.projects")}</DropdownMenuLabel>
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
                  <DropdownMenuLabel>{t("common.noOrganization")}</DropdownMenuLabel>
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

function Counts({ k }: { k: string }) {
  const failedInbound = useInboundList({ status: "failed" });
  const hooks = useWebhookEndpoints();
  const domains = useDomains();
  if (k === "inbound") {
    const n = failedInbound.data?.pages[0]?.data.length ?? 0;
    return n > 0 ? <span className="count"><Mark status="failed" label={`${n} ${t("common.failed")}`} />{n}</span> : null;
  }
  if (k === "webhooks") {
    const n = hooks.data?.data.filter((e) => e.status === "failing").length ?? 0;
    return n > 0 ? <span className="count"><Mark status="failing" label={`${n} ${t("common.failing")}`} />{n}</span> : null;
  }
  if (k === "domains") {
    // ui.md 1.1: domains not verified (pending or failing), as the Overview
    // attention list and the Domains screen's first-unverified pick them.
    const n = domains.data?.data.filter((d) => d.status !== "verified").length ?? 0;
    return n > 0 ? (
      <span className="count" data-testid="domains-counter">
        <Mark status="pending" label={`${n} ${t("common.notVerified")}`} />
        {n}
      </span>
    ) : null;
  }
  return null;
}

// ui.md 4.1 step 4: while setup is unfinished, the Overview item carries the
// number of steps left, derived with the same inputs as the Overview
// checklist (#90). One component, so the four list queries mount once in the
// shell (react-query dedupes them against the Overview's own hooks).
function SetupCounter() {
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
      <Mark status="pending" label={`${left} ${t("common.setupStep")} ${t("common.left")}`} />
      {left}
    </span>
  );
}

function Health() {
  const h = useHealth();
  if (!h.data) return <div className="health"><span className="subtle">{t("common.checkingWorkers")}</span></div>;
  const { status, version, workers, queue_depth, oldest_job_seconds } = h.data;
  const word = status === "healthy" ? t("common.workersHealthy") : status === "degraded" ? t("common.workersDegraded") : t("common.workersDown");
  return (
    <Tooltip>
      <TooltipTrigger render={<button type="button" className="health" data-testid="health" />}>
        <Mark status={status} label="" />
        <span>{word}</span>
        <span className="v"><Glyph className="mr-1 size-4" />v{version.split("-")[0]}</span>
      </TooltipTrigger>
      <TooltipContent side="right">
        {workers.running} of {workers.total} workers running. {queue_depth} jobs queued, oldest {oldest_job_seconds} s. herald v{version}.
      </TooltipContent>
    </Tooltip>
  );
}

export function Sidebar({ onNavigate }: { onNavigate?: () => void }) {
  const project = useProject();
  const me = useMe();
  const logout = useLogout();
  const navigate = useNavigate();
  const { openPalette } = useShell();
  const user = me.data?.user;
  const role = me.data?.projects.find((p) => p.slug === project)?.role;
  const [securityOpen, setSecurityOpen] = useState(false);
  const mode = useMode();
  const { lang, setLang } = useLanguage();
  return (
    <LayoutGroup id={onNavigate ? "sheet" : "rail"}>
    <nav className="sidebar h-full" aria-label={t("common.projects")}>
      <ProjectSwitcher />
      <button type="button" className="jump" onClick={openPalette} data-testid="jump">
        <Search size={16} />
        <span className="lbl">{t("common.searchOrJump")}</span>
        <Kbd>Ctrl K</Kbd>
      </button>
      <div className="nav">
        {NAV.map((g, gi) => (
          <div className="nav-group" key={g.label ?? gi}>
            {(g.labelKey ?? g.label) && <div className="nav-label">{g.labelKey ? t(g.labelKey) : g.label}</div>}
            {g.items.filter((it) => it.key !== "sandbox" || mode === "test").map((it) => (
              <NavLink key={it.key} to={`/p/${project}/${it.path}${modeSuffix(mode)}`} className="nav-item" onClick={onNavigate} data-testid={`nav-${it.key}`}>
                {({ isActive }) => (
                  <>
                    {isActive && <motion.span layoutId="nav-pennant" className="pennant" transition={springLayout} />}
                    <it.icon size={17} strokeWidth={1.5} />
                    <span>{t(`nav.${it.key}`)}</span>
                    {it.key === "overview" ? <SetupCounter /> : <Counts k={it.key} />}
                  </>
                )}
              </NavLink>
            ))}
          </div>
        ))}
      </div>
      <div className="side-foot">
        <Health />
        {user && (
          <div className="me">
            <span className="avatar">{user.name.split(" ").map((s) => s[0]).join("").slice(0, 2)}</span>
            <span className="truncate">{user.name}</span>
            {role && <span className="role capitalize">{role}</span>}
            <Button
              variant="ghost"
              size="icon"
              aria-label={t("common.securitySettings")}
              title={t("common.securitySettings")}
              data-testid="security-open"
              onClick={() => setSecurityOpen(true)}
            >
              <KeyRound size={16} />
            </Button>
            <Button
              variant="ghost"
              size="icon"
              aria-label={t("common.signOut")}
              title={t("common.signOut")}
              data-testid="sign-out"
              disabled={logout.isPending}
              onClick={() => logout.mutate(undefined, { onSuccess: () => void navigate("/login", { replace: true }) })}
            >
              <LogOut size={16} />
            </Button>
          </div>
        )}
      </div>
      <div className="lang-switch" role="group" aria-label={t("common.language")} data-testid="language-switch">
          <Button variant="ghost" size="sm" aria-pressed={lang === "en"} onClick={() => setLang("en")} data-testid="lang-en">EN</Button>
          <Button variant="ghost" size="sm" aria-pressed={lang === "cs"} onClick={() => setLang("cs")} data-testid="lang-cs">ČS</Button>
        </div>
      <SecurityDialog open={securityOpen} onOpenChange={setSecurityOpen} />
    </nav>
    </LayoutGroup>
  );
}
