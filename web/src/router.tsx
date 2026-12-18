import { Copy, Plus } from "lucide-react";
import { lazy, Suspense, useState, type FormEvent, type ReactNode } from "react";
import { createBrowserRouter, Navigate, useRouteError } from "react-router";
import { toast } from "sonner";

import { useCreateProject, useLogout, useMe } from "@/api/queries";
import { ErrorState, Loading } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { authGate } from "@/lib/auth";
import { t, useLocale } from "@/lib/i18n";
import { AppShell } from "@/shell/app-shell";

const Overview = lazy(() => import("@/routes/overview"));
const Analytics = lazy(() => import("@/routes/analytics"));
const Emails = lazy(() => import("@/routes/emails"));
const EmailDetail = lazy(() => import("@/routes/email"));
const Inbound = lazy(() => import("@/routes/inbound"));
const InboundMessage = lazy(() => import("@/routes/inbound-message"));
const Routes = lazy(() => import("@/routes/routes"));
const Sandbox = lazy(() => import("@/routes/sandbox"));
const Domains = lazy(() => import("@/routes/domains"));
const Suppressions = lazy(() => import("@/routes/suppressions"));
const Contacts = lazy(() => import("@/routes/contacts"));
const Providers = lazy(() => import("@/routes/providers"));
const Projects = lazy(() => import("@/routes/projects"));
const Organizations = lazy(() => import("@/routes/organizations"));
const ApiKeys = lazy(() => import("@/routes/api-keys"));
const Segments = lazy(() => import("@/routes/segments"));
const SegmentContacts = lazy(() => import("@/routes/segment"));
const Broadcasts = lazy(() => import("@/routes/broadcasts"));
const BroadcastNew = lazy(() => import("@/routes/broadcast-new"));
const BroadcastDetail = lazy(() => import("@/routes/broadcast"));
const Triggers = lazy(() => import("@/routes/triggers"));
const TriggerDetail = lazy(() => import("@/routes/trigger"));
const Webhooks = lazy(() => import("@/routes/webhooks"));
const Settings = lazy(() => import("@/routes/settings"));
const EventLog = lazy(() => import("@/routes/events"));
const Templates = lazy(() => import("@/routes/templates"));
const SmsMessages = lazy(() => import("@/routes/sms"));
const SmsMessageDetail = lazy(() => import("@/routes/sms-message"));
const SmsSenders = lazy(() => import("@/routes/sms-senders"));
const SmsInbound = lazy(() => import("@/routes/sms-inbound"));
const PushMessages = lazy(() => import("@/routes/push"));
const PushMessageDetail = lazy(() => import("@/routes/push-message"));
const PushSubscriptions = lazy(() => import("@/routes/push-subscriptions"));
const PushSenders = lazy(() => import("@/routes/push-senders"));
// The first-run shell (step rail + brand) for Home's no-project state:
// lazy like the login/bootstrap screens that own it today.
const AuthShell = lazy(() => import("@/components/auth-shell").then((m) => ({ default: m.AuthShell })));
const Setup = lazy(() => import("@/routes/setup"));
const Login = lazy(() => import("@/routes/login"));
const Bootstrap = lazy(() => import("@/routes/bootstrap"));
const InviteAccept = lazy(() => import("@/routes/invite-accept"));

// Mirrors the API slug rule (routes/projects.tsx slugValid); duplicated
// here so this first paint does not pull the lazy Projects screen in.
const SLUG_SHAPE = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/;

/** "/" opens the first project the user can see. */
function Home() {
  useLocale();
  const me = useMe();
  const create = useCreateProject();
  const logout = useLogout();
  const [name, setName] = useState("");
  const [slug, setSlug] = useState("");
  const [firstKey, setFirstKey] = useState<string | null>(null);
  const [copied, setCopied] = useState(false);
  const gate = authGate(me.error);
  if (gate === "bootstrap") return <Navigate to="/bootstrap" replace />;
  if (gate === "login") return <Navigate to="/login" replace />;
  if (me.isError) return <div className="mx-auto max-w-xl p-10"><ErrorState error={me.error} retry={() => void me.refetch()} /></div>;
  const first = me.data?.projects[0];
  if (!me.data) return <div className="p-10"><Loading /></div>;
  // Step two of the same five-step journey bootstrap opened (routes/bootstrap.tsx):
  // the owner account exists, the project does not yet.
  const steps = [
    { t: t("Create the owner account") },
    { t: t("Name your project") },
    { t: t("Add a sending domain") },
    { t: t("Publish its DNS records") },
    { t: t("Send a test email") },
  ];
  const shell = (children: ReactNode) => (
    <Suspense fallback={<div className="p-10"><Loading /></div>}>
      <AuthShell
        title={t("Set up herald")}
        sub={t("Name your project: step two from an empty instance to your first delivered email.")}
        steps={steps}
        current={1}
      >
        {children}
      </AuthShell>
    </Suspense>
  );
  // The one-time key wins over the redirect below: creating the project
  // invalidates /v1/me, so `first` appears before the user has copied it.
  if (firstKey) {
    return shell(
      <>
        <h1>{t("Create your first project")}</h1>
        <section className="card mt-10 max-w-md" data-testid="first-key" aria-label={t("First API key")}>
          <div className="eyebrow-st"><span className="pill">{t("shown once")}</span></div>
          <h2 className="mt-2">{t("First key for the new project")}</h2>
          <p className="text-sm text-fg-muted">{t("Copy it now. herald stores only its hash, so it cannot be shown again.")}</p>
          <code className="mt-3 block break-all font-mono text-sm">{firstKey}</code>
          <div className="actions mt-4">
            <Button
              size="sm"
              onClick={() => {
                void navigator.clipboard.writeText(firstKey).then(() => setCopied(true));
              }}
            >
              <Copy size={14} /> {copied ? t("Copied") : t("Copy key")}
            </Button>
            <Button variant="secondary" size="sm" onClick={() => setFirstKey(null)}>{t("Done")}</Button>
          </div>
        </section>
      </>,
    );
  }
  if (!first) {
    // No membership yet (fresh bootstrap owner): the way in is creating
    // the first project, which also makes this account its owner. The
    // one-time key is held here so the redirect below cannot hide it.
    const slugOk = slug === "" || SLUG_SHAPE.test(slug);
    const submit = (e: FormEvent) => {
      e.preventDefault();
      if (!SLUG_SHAPE.test(slug) || name.trim() === "") return;
      create.mutate(
        { slug, name: name.trim() },
        {
          onSuccess: (d) => {
            setFirstKey(d.api_key.key);
            setName("");
            setSlug("");
            setCopied(false);
          },
          onError: (err) => toast.error(t("Could not create the project"), { description: err.message }),
        },
      );
    };
    return shell(
      <>
        <h1>{t("Create your first project")}</h1>
        <p className="lead">{t("This account has no projects yet.")} {t("Create the first project below; it starts with one admin API key.")}</p>
        <form onSubmit={submit} className="mt-10 grid max-w-md gap-5" data-testid="first-project-form" noValidate>
            <div className="grid gap-2">
              <Label htmlFor="first-project-name">{t("Name")}</Label>
              <Input id="first-project-name" value={name} onChange={(e) => setName(e.target.value)} placeholder="Northwind" autoComplete="off" data-testid="first-project-name" />
            </div>
            <div className="grid gap-2">
              <Label htmlFor="first-project-slug">{t("Slug")}</Label>
              <Input
                id="first-project-slug"
                value={slug}
                onChange={(e) => setSlug(e.target.value)}
                placeholder="northwind"
                autoComplete="off"
                spellCheck={false}
                aria-invalid={!slugOk}
                aria-describedby={!slugOk ? "first-slug-error" : undefined}
                className="font-mono"
                data-testid="first-project-slug"
              />
              {!slugOk
                ? <p id="first-slug-error" role="alert" className="text-sm text-fg-muted">{t("Lowercase letters, digits and hyphens; starts and ends with a letter or digit.")}</p>
                : <p className="text-sm text-fg-muted">{t("Used in the dashboard address and the Herald-Project header.")}</p>}
            </div>
            <div className="flex flex-wrap items-center gap-3">
              <Button type="submit" disabled={!SLUG_SHAPE.test(slug) || name.trim() === "" || create.isPending} data-testid="create-first-project">
                <Plus size={16} /> {t("Create project")}
              </Button>
              <Button
                type="button"
                variant="secondary"
                disabled={logout.isPending}
                onClick={() => logout.mutate()}
                data-testid="no-projects-sign-out"
              >
                {t("Sign out")}
              </Button>
            </div>
        </form>
      </>,
    );
  }
  return <Navigate to={`/p/${first.slug}/overview`} replace />;
}

/** A render error inside a screen: say so, keep the request id, offer a reload. */
function Crashed() {
  useLocale();
  const error = useRouteError();
  return (
    <div className="mx-auto max-w-xl p-10">
      <ErrorState error={error instanceof Error ? error : new Error(t("This screen failed to render."))} retry={() => window.location.reload()} />
    </div>
  );
}

function NotFound() {
  useLocale();
  return (
    <div className="mx-auto max-w-xl p-10">
      <h1 className="mb-2 text-2xl font-semibold">{t("Nothing here")}</h1>
      <p className="text-fg-muted">{t("This address is not a page in herald.")} <a className="link" href="/">{t("Go to the overview")}</a>.</p>
    </div>
  );
}

export const router = createBrowserRouter([
  { path: "/", element: <Home /> },
  { path: "/login", element: <Suspense fallback={<div className="p-10"><Loading /></div>}><Login /></Suspense>, errorElement: <Crashed /> },
  { path: "/bootstrap", element: <Suspense fallback={<div className="p-10"><Loading /></div>}><Bootstrap /></Suspense>, errorElement: <Crashed /> },
  { path: "/invite", element: <Suspense fallback={<div className="p-10"><Loading /></div>}><InviteAccept /></Suspense>, errorElement: <Crashed /> },
  { path: "/p/:project/setup", element: <Suspense fallback={<div className="p-10"><Loading /></div>}><Setup /></Suspense>, errorElement: <Crashed /> },
  {
    path: "/p/:project",
    element: <AppShell />,
    errorElement: <Crashed />,
    children: [
      {
        // Keeps the shell when one screen fails to render.
        errorElement: <Crashed />,
        children: [
          { index: true, element: <Navigate to="overview" replace /> },
          { path: "overview", element: <Overview /> },
          { path: "analytics", element: <Analytics /> },
          { path: "emails", element: <Emails /> },
          { path: "emails/:id", element: <EmailDetail /> },
          { path: "sandbox", element: <Sandbox /> },
          { path: "inbound", element: <Inbound /> },
          { path: "inbound/:id", element: <InboundMessage /> },
          { path: "routes", element: <Routes /> },
          { path: "domains", element: <Domains /> },
          { path: "domains/:id", element: <Domains /> },
          { path: "suppressions", element: <Suppressions /> },
          { path: "contacts", element: <Contacts /> },
          { path: "providers", element: <Providers /> },
          { path: "providers/:id", element: <Providers /> },
          { path: "api-keys", element: <ApiKeys /> },
          { path: "segments", element: <Segments /> },
          { path: "segments/:id", element: <SegmentContacts /> },
          { path: "broadcasts", element: <Broadcasts /> },
          { path: "broadcasts/new", element: <BroadcastNew /> },
          { path: "broadcasts/:id", element: <BroadcastDetail /> },
          { path: "triggers", element: <Triggers /> },
          { path: "triggers/:id", element: <TriggerDetail /> },
          { path: "webhooks", element: <Webhooks /> },
          { path: "webhooks/:id", element: <Webhooks /> },
          { path: "settings", element: <Settings /> },
          { path: "events", element: <EventLog /> },
          { path: "projects", element: <Projects /> },
          { path: "projects/:slug", element: <Projects /> },
          { path: "organizations", element: <Organizations /> },
          { path: "organizations/:id", element: <Organizations /> },
          { path: "templates", element: <Templates /> },
          { path: "templates/:id", element: <Templates /> },
          { path: "sms", element: <SmsMessages /> },
          { path: "sms/senders", element: <SmsSenders /> },
          { path: "sms/inbound", element: <SmsInbound /> },
          { path: "sms/:id", element: <SmsMessageDetail /> },
          { path: "push", element: <PushMessages /> },
          { path: "push/subscriptions", element: <PushSubscriptions /> },
          { path: "push/senders", element: <PushSenders /> },
          { path: "push/:id", element: <PushMessageDetail /> },
          { path: "*", element: <NotFound /> },
        ],
      },
    ],
  },
  { path: "*", element: <NotFound /> },
]);
