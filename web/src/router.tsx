import { lazy, Suspense } from "react";
import { createBrowserRouter, Link, Navigate, useLocation, useRouteError } from "react-router";

import { useMe } from "@/api/queries/auth";
import { QuietTrumpet } from "@/components/brand/marks";
import { ErrorState, Loading } from "@/components/common";
import { buttonVariants } from "@/components/ui/button";
import { authGate } from "@/lib/auth";
import { t, useLocale } from "@/lib/i18n";
import { AppShell } from "@/shell/app-shell";

const routeLoaders = {
  overview: () => import("@/routes/overview"),
  analytics: () => import("@/routes/analytics"),
  costs: () => import("@/routes/costs"),
  emails: () => import("@/routes/emails"),
  inbound: () => import("@/routes/inbound"),
  routes: () => import("@/routes/routes"),
  sandbox: () => import("@/routes/sandbox"),
  domains: () => import("@/routes/domains"),
  suppressions: () => import("@/routes/suppressions"),
  contacts: () => import("@/routes/contacts"),
  providers: () => import("@/routes/providers"),
  projects: () => import("@/routes/projects"),
  organizations: () => import("@/routes/organizations"),
  "api-keys": () => import("@/routes/api-keys"),
  connect: () => import("@/routes/connect"),
  segments: () => import("@/routes/segments"),
  broadcasts: () => import("@/routes/broadcasts"),
  triggers: () => import("@/routes/triggers"),
  webhooks: () => import("@/routes/webhooks"),
  settings: () => import("@/routes/settings"),
  events: () => import("@/routes/events"),
  templates: () => import("@/routes/templates"),
  sms: () => import("@/routes/sms"),
  "sms/conversations": () => import("@/routes/sms-conversations"),
  "sms/senders": () => import("@/routes/sms-senders"),
  "sms/inbound": () => import("@/routes/sms-inbound"),
  "sms/templates": () => import("@/routes/sms-templates"),
  "sms/broadcasts": () => import("@/routes/sms-broadcasts"),
  "sms/lookup": () => import("@/routes/sms-lookup"),
  push: () => import("@/routes/push"),
  "push/subscriptions": () => import("@/routes/push-subscriptions"),
  "push/senders": () => import("@/routes/push-senders"),
  verifications: () => import("@/routes/verifications"),
  voice: () => import("@/routes/voice"),
  "voice/senders": () => import("@/routes/voice-senders"),
  "voice/inbound": () => import("@/routes/voice-inbound"),
  playground: () => import("@/routes/playground"),
};

const routeLoaderMap = new Map<string, () => Promise<unknown>>(Object.entries(routeLoaders));

const prefetchedRoutes = new Set<string>();

/** Prefetch a lazy route chunk once on nav hover or focus. */
export function prefetchRoute(path: string): void {
  if (prefetchedRoutes.has(path)) return;
  const loader = routeLoaderMap.get(path);
  if (!loader) return;
  prefetchedRoutes.add(path);
  void loader().catch(() => {
    prefetchedRoutes.delete(path);
  });
}

const Overview = lazy(routeLoaders.overview);
const Analytics = lazy(routeLoaders.analytics);
const Costs = lazy(routeLoaders.costs);
const Emails = lazy(routeLoaders.emails);
const EmailDetail = lazy(() => import("@/routes/email"));
const Inbound = lazy(routeLoaders.inbound);
const InboundMessage = lazy(() => import("@/routes/inbound-message"));
const Routes = lazy(routeLoaders.routes);
const Sandbox = lazy(routeLoaders.sandbox);
const Domains = lazy(routeLoaders.domains);
const Suppressions = lazy(routeLoaders.suppressions);
const Contacts = lazy(routeLoaders.contacts);
const Providers = lazy(routeLoaders.providers);
const Projects = lazy(routeLoaders.projects);
const Organizations = lazy(routeLoaders.organizations);
const ApiKeys = lazy(routeLoaders["api-keys"]);
const Connect = lazy(routeLoaders.connect);
const Segments = lazy(routeLoaders.segments);
const SegmentContacts = lazy(() => import("@/routes/segment"));
const Broadcasts = lazy(routeLoaders.broadcasts);
const BroadcastNew = lazy(() => import("@/routes/broadcast-new"));
const BroadcastDetail = lazy(() => import("@/routes/broadcast"));
const Triggers = lazy(routeLoaders.triggers);
const TriggerDetail = lazy(() => import("@/routes/trigger"));
const Webhooks = lazy(routeLoaders.webhooks);
const Settings = lazy(routeLoaders.settings);
const EventLog = lazy(routeLoaders.events);
const Templates = lazy(routeLoaders.templates);
const SmsMessages = lazy(routeLoaders.sms);
const SmsConversations = lazy(routeLoaders["sms/conversations"]);
const SmsMessageDetail = lazy(() => import("@/routes/sms-message"));
const SmsSenders = lazy(routeLoaders["sms/senders"]);
const SmsInbound = lazy(routeLoaders["sms/inbound"]);
const SmsTemplates = lazy(routeLoaders["sms/templates"]);
const SmsBroadcasts = lazy(routeLoaders["sms/broadcasts"]);
const SmsLookup = lazy(routeLoaders["sms/lookup"]);
const PushMessages = lazy(routeLoaders.push);
const PushMessageDetail = lazy(() => import("@/routes/push-message"));
const PushSubscriptions = lazy(routeLoaders["push/subscriptions"]);
const PushSenders = lazy(routeLoaders["push/senders"]);
const Verifications = lazy(routeLoaders.verifications);
const VoiceCalls = lazy(routeLoaders.voice);
const VoiceCallDetail = lazy(() => import("@/routes/voice-call"));
const VoiceSenders = lazy(routeLoaders["voice/senders"]);
const VoiceInbound = lazy(routeLoaders["voice/inbound"]);
const Playground = lazy(routeLoaders.playground);
const Setup = lazy(() => import("@/routes/setup"));
const Login = lazy(() => import("@/routes/login"));
const Bootstrap = lazy(() => import("@/routes/bootstrap"));
const OAuthConsent = lazy(() => import("@/routes/oauth-consent"));
const InviteAccept = lazy(() => import("@/routes/invite-accept"));

/** Resolves "/" and Resend-style root URLs (/emails, /domains, ...) into the
 *  user's active workspace. The API provisions a personal workspace when none
 *  exists, so an empty list here means the server broke that invariant rather
 *  than a step the user must do. */
function WorkspaceRedirect({ target }: { target?: string }) {
  useLocale();
  const me = useMe();
  const location = useLocation();
  const gate = authGate(me.error);
  const destPath = target ?? location.pathname + location.search;
  if (gate === "bootstrap" || gate === "login") {
    if (target === "/overview") return <Navigate to={`/${gate}`} replace />;
    return <Navigate to={`/${gate}?next=${encodeURIComponent(destPath)}`} replace />;
  }
  if (me.isError) return <div className="mx-auto max-w-xl p-10"><ErrorState error={me.error} retry={() => void me.refetch()} /></div>;
  if (!me.data) return <div className="p-10"><Loading /></div>;
  const first = me.data.projects[0];
  if (!first) {
    return (
      <div className="mx-auto max-w-xl p-10">
        <ErrorState error={new Error(t("The server did not provision this account's project. Try again shortly."))} retry={() => void me.refetch()} />
      </div>
    );
  }
  return <Navigate to={`/p/${first.slug}${destPath}`} replace />;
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
  const { pathname } = useLocation();
  return (
    <main className="lost">
      <QuietTrumpet />
      <p className="lost-n" aria-hidden="true">404</p>
      <h1>{t("Page not found")}</h1>
      <p>{t("This address does not match any screen or record in this workspace.")}</p>
      <code>{pathname}</code>
      <div className="actions">
        <Link className={buttonVariants()} to="/overview">{t("Go to the overview")}</Link>
        <Link className={buttonVariants({ variant: "secondary" })} to="/emails">{t("Emails")}</Link>
        <Link className={buttonVariants({ variant: "secondary" })} to="/settings">{t("Settings")}</Link>
      </div>
    </main>
  );
}

export const router = createBrowserRouter([
  { path: "/", element: <WorkspaceRedirect target="/overview" /> },
  // /dashboard existed only for the removed projectless stopgap; keep old
  // bookmarks moving into the provisioned workspace.
  { path: "/dashboard", element: <WorkspaceRedirect target="/overview" /> },
  // Resend-style root-level URLs resolve into the active workspace without
  // requiring the caller to know a /p/:project prefix.
  ...[
    "/overview",
    "/analytics",
    "/costs",
    "/emails",
    "/emails/*",
    "/sandbox",
    "/inbound",
    "/inbound/*",
    "/routes",
    "/domains",
    "/domains/*",
    "/suppressions",
    "/contacts",
    "/providers",
    "/providers/*",
    "/api-keys",
    "/connect",
    "/segments",
    "/segments/*",
    "/broadcasts",
    "/broadcasts/*",
    "/triggers",
    "/triggers/*",
    "/webhooks",
    "/webhooks/*",
    "/settings",
    "/events",
    "/projects",
    "/projects/*",
    "/organizations",
    "/organizations/*",
    "/templates",
    "/templates/*",
    "/sms",
    "/sms/*",
    "/push",
    "/push/*",
    "/verifications",
    "/voice",
    "/voice/*",
    "/playground",
    "/setup",
  ].map((path) => ({ path, element: <WorkspaceRedirect /> })),
  { path: "/login", element: <Suspense fallback={<div className="p-10"><Loading /></div>}><Login /></Suspense>, errorElement: <Crashed /> },
  { path: "/bootstrap", element: <Suspense fallback={<div className="p-10"><Loading /></div>}><Bootstrap /></Suspense>, errorElement: <Crashed /> },
  { path: "/oauth/consent", element: <Suspense fallback={<div className="p-10"><Loading /></div>}><OAuthConsent /></Suspense>, errorElement: <Crashed /> },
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
          { path: "costs", element: <Costs /> },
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
          { path: "connect", element: <Connect /> },
          { path: "segments", element: <Segments /> },
          { path: "segments/:id", element: <SegmentContacts /> },
          { path: "broadcasts", element: <Broadcasts /> },
          { path: "broadcasts/new", element: <BroadcastNew /> },
          { path: "broadcasts/:id", element: <BroadcastDetail /> },
          { path: "broadcasts/:id/edit", element: <BroadcastNew /> },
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
          { path: "sms/conversations", element: <SmsConversations /> },
          { path: "sms/senders", element: <SmsSenders /> },
          { path: "sms/inbound", element: <SmsInbound /> },
          { path: "sms/templates", element: <SmsTemplates /> },
          { path: "sms/broadcasts", element: <SmsBroadcasts /> },
          { path: "sms/lookup", element: <SmsLookup /> },
          { path: "sms/:id", element: <SmsMessageDetail /> },
          { path: "push", element: <PushMessages /> },
          { path: "push/subscriptions", element: <PushSubscriptions /> },
          { path: "push/senders", element: <PushSenders /> },
          { path: "push/:id", element: <PushMessageDetail /> },
          { path: "verifications", element: <Verifications /> },
          { path: "voice", element: <VoiceCalls /> },
          { path: "voice/senders", element: <VoiceSenders /> },
          { path: "voice/inbound", element: <VoiceInbound /> },
          { path: "voice/:id", element: <VoiceCallDetail /> },
          { path: "playground", element: <Playground /> },
          { path: "*", element: <NotFound /> },
        ],
      },
    ],
  },
  { path: "*", element: <NotFound /> },
]);
