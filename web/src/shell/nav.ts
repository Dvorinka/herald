import { Ban, Bell, BellRing, Building2, Cable, ChartColumn, Coins, Filter, FlaskConical, FolderGit2, Globe, Inbox, KeyRound, LayoutDashboard, LayoutTemplate, MessagesSquare, MessageSquareText, PhoneCall, PhoneIncoming, PhoneOutgoing, Route, ScrollText, Search, Send, Server, Settings as SettingsIcon, Share2, ShieldCheck, Smartphone, Terminal, Users, Webhook, Zap, type LucideIcon } from "lucide-react";

export interface NavItem {
  key: string;
  label: string;
  path: string;
  icon: LucideIcon;
  /** Second key of the G + letter shortcut. */
  hotkey: string;
  /** Route prefixes that keep this sidebar hub highlighted. Defaults to `path`. */
  match?: string[];
}

// Only screens that exist. ui.md lists the rest of the IA; each appears here
// when its API and screen land.
export interface NavGroup {
  key?: string;
  label?: string;
  items: NavItem[];
}

// Every destination, used by the palette, the G-shortcuts and breadcrumbs.
// The sidebar shows the shorter hub list below; sub-pages stay one keystroke
// or tab away.
const DETAIL_NAV: NavGroup[] = [
  { items: [{ key: "overview", label: "Overview", path: "overview", icon: LayoutDashboard, hotkey: "o" }] },
  {
    label: "Mail",
    items: [
      { key: "emails", label: "Emails", path: "emails", icon: Send, hotkey: "e" },
      { key: "inbound", label: "Inbound", path: "inbound", icon: Inbox, hotkey: "i" },
      { key: "routes", label: "Routes", path: "routes", icon: Route, hotkey: "g" },
      { key: "templates", label: "Templates", path: "templates", icon: LayoutTemplate, hotkey: "t" },
      // Test mode only (ui.md sections 1.1, 3.18); sidebar and palette hide it in Live.
      { key: "sandbox", label: "Sandbox", path: "sandbox", icon: FlaskConical, hotkey: "" },
    ],
  },
  {
    label: "SMS",
    items: [
      { key: "sms-conversations", label: "Conversations", path: "sms/conversations", icon: MessagesSquare, hotkey: "" },
      { key: "sms", label: "Messages", path: "sms", icon: MessageSquareText, hotkey: "m" },
      { key: "sms-senders", label: "Senders", path: "sms/senders", icon: Smartphone, hotkey: "" },
      { key: "sms-inbound", label: "Inbound SMS", path: "sms/inbound", icon: Inbox, hotkey: "" },
      { key: "sms-templates", label: "Templates", path: "sms/templates", icon: LayoutTemplate, hotkey: "" },
      { key: "sms-broadcasts", label: "Broadcasts", path: "sms/broadcasts", icon: Share2, hotkey: "" },
      { key: "sms-lookup", label: "Lookup", path: "sms/lookup", icon: Search, hotkey: "" },
    ],
  },
  {
    label: "Push",
    items: [
      { key: "push", label: "Messages", path: "push", icon: Bell, hotkey: "" },
      { key: "push-subscriptions", label: "Subscriptions", path: "push/subscriptions", icon: BellRing, hotkey: "" },
      { key: "push-senders", label: "Senders", path: "push/senders", icon: Smartphone, hotkey: "" },
    ],
  },
  {
    label: "Voice",
    items: [
      { key: "voice", label: "Calls", path: "voice", icon: PhoneCall, hotkey: "z" },
      { key: "voice-senders", label: "Senders", path: "voice/senders", icon: PhoneOutgoing, hotkey: "" },
      { key: "voice-inbound", label: "Inbound calls", path: "voice/inbound", icon: PhoneIncoming, hotkey: "" },
    ],
  },
  {
    label: "Audience",
    items: [
      { key: "contacts", label: "Contacts", path: "contacts", icon: Users, hotkey: "c" },
      { key: "segments", label: "Segments & topics", path: "segments", icon: Filter, hotkey: "a" },
      { key: "broadcasts", label: "Broadcasts", path: "broadcasts", icon: Share2, hotkey: "b" },
      { key: "triggers", label: "Triggers", path: "triggers", icon: Zap, hotkey: "r" },
    ],
  },
  {
    label: "Deliverability",
    items: [
      { key: "analytics", label: "Analytics", path: "analytics", icon: ChartColumn, hotkey: "n" },
      { key: "costs", label: "Costs", path: "costs", icon: Coins, hotkey: "x" },
      { key: "domains", label: "Domains", path: "domains", icon: Globe, hotkey: "d" },
      { key: "providers", label: "Providers", path: "providers", icon: Server, hotkey: "v" },
      // G S in ui.md section 1.1 is Settings on main's nav; suppressions takes G U.
      { key: "suppressions", label: "Suppressions", path: "suppressions", icon: Ban, hotkey: "u" },
    ],
  },
  {
    label: "Developers",
    items: [
      { key: "connect", label: "Connect", path: "connect", icon: Cable, hotkey: "j" },
      { key: "api-keys", label: "API keys", path: "api-keys", icon: KeyRound, hotkey: "k" },
      { key: "verifications", label: "Verifications", path: "verifications", icon: ShieldCheck, hotkey: "y" },
      { key: "playground", label: "Playground", path: "playground", icon: Terminal, hotkey: "q" },
      { key: "webhooks", label: "Webhooks", path: "webhooks", icon: Webhook, hotkey: "w" },
      { key: "events", label: "Event log", path: "events", icon: ScrollText, hotkey: "l" },
      { key: "settings", label: "Settings", path: "settings", icon: SettingsIcon, hotkey: "s" },
    ],
  },
  {
    key: "instance",
    label: "Instance",
    items: [
      { key: "projects", label: "Projects", path: "projects", icon: FolderGit2, hotkey: "p" },
      { key: "organizations", label: "Organizations", path: "organizations", icon: Building2, hotkey: "" },
    ],
  },
];

export const ALL_NAV = DETAIL_NAV.flatMap((g) => g.items);

// The sidebar: one entry per hub. Its sub-pages are tabs inside the hub, so
// the whole menu fits without scrolling on a laptop screen.
export const NAV: NavGroup[] = [
  {
    items: [
      { key: "overview", label: "Overview", path: "overview", icon: LayoutDashboard, hotkey: "o" },
      { key: "emails", label: "Mail", path: "emails", icon: Send, hotkey: "e", match: ["emails", "inbound", "routes", "templates", "sandbox"] },
      { key: "contacts", label: "Audience", path: "contacts", icon: Users, hotkey: "c", match: ["contacts", "segments", "broadcasts", "triggers"] },
    ],
  },
  {
    label: "Channels",
    items: [
      { key: "sms", label: "SMS", path: "sms", icon: MessageSquareText, hotkey: "m" },
      { key: "push", label: "Push", path: "push", icon: Bell, hotkey: "" },
      { key: "voice", label: "Voice", path: "voice", icon: PhoneCall, hotkey: "z" },
    ],
  },
  {
    label: "Deliverability",
    items: [
      { key: "domains", label: "Domains", path: "domains", icon: Globe, hotkey: "d" },
      { key: "providers", label: "Providers", path: "providers", icon: Server, hotkey: "v" },
      { key: "suppressions", label: "Suppressions", path: "suppressions", icon: Ban, hotkey: "u" },
      { key: "analytics", label: "Insights", path: "analytics", icon: ChartColumn, hotkey: "n", match: ["analytics", "costs"] },
    ],
  },
  {
    label: "Developers",
    items: [
      { key: "connect", label: "Connect", path: "connect", icon: Cable, hotkey: "j", match: ["connect", "playground"] },
      { key: "api-keys", label: "API keys", path: "api-keys", icon: KeyRound, hotkey: "k" },
      { key: "webhooks", label: "Webhooks", path: "webhooks", icon: Webhook, hotkey: "w" },
      { key: "events", label: "Event log", path: "events", icon: ScrollText, hotkey: "l" },
      { key: "verifications", label: "Verifications", path: "verifications", icon: ShieldCheck, hotkey: "y" },
    ],
  },
  {
    key: "utility",
    items: [{ key: "settings", label: "Settings", path: "settings", icon: SettingsIcon, hotkey: "s" }],
  },
  {
    key: "instance",
    label: "Instance",
    items: [
      { key: "projects", label: "Projects", path: "projects", icon: FolderGit2, hotkey: "p" },
      { key: "organizations", label: "Organizations", path: "organizations", icon: Building2, hotkey: "" },
    ],
  },
];

export interface HubTab {
  key: string;
  label: string;
  path: string;
  /** Shown only in Test mode. */
  testOnly?: boolean;
  /** Alternate test id for the mode-only tab the shell still opens by name. */
  testId?: string;
}

export interface Hub {
  key: string;
  label: string;
  tabs: HubTab[];
}

export const HUBS: Hub[] = [
  {
    key: "mail",
    label: "Mail",
    tabs: [
      { key: "emails", label: "Emails", path: "emails" },
      { key: "inbound", label: "Inbound", path: "inbound" },
      { key: "routes", label: "Routes", path: "routes" },
      { key: "templates", label: "Templates", path: "templates" },
      { key: "sandbox", label: "Sandbox", path: "sandbox", testOnly: true, testId: "nav-sandbox" },
    ],
  },
  {
    key: "audience",
    label: "Audience",
    tabs: [
      { key: "contacts", label: "Contacts", path: "contacts" },
      { key: "segments", label: "Segments & topics", path: "segments" },
      { key: "broadcasts", label: "Broadcasts", path: "broadcasts" },
      { key: "triggers", label: "Triggers", path: "triggers" },
    ],
  },
  {
    key: "sms",
    label: "SMS",
    tabs: [
      { key: "sms", label: "Messages", path: "sms" },
      { key: "sms-conversations", label: "Conversations", path: "sms/conversations" },
      { key: "sms-senders", label: "Senders", path: "sms/senders" },
      { key: "sms-inbound", label: "Inbound SMS", path: "sms/inbound" },
      { key: "sms-templates", label: "Templates", path: "sms/templates" },
      { key: "sms-broadcasts", label: "Broadcasts", path: "sms/broadcasts" },
      { key: "sms-lookup", label: "Lookup", path: "sms/lookup" },
    ],
  },
  {
    key: "push",
    label: "Push",
    tabs: [
      { key: "push", label: "Messages", path: "push" },
      { key: "push-subscriptions", label: "Subscriptions", path: "push/subscriptions" },
      { key: "push-senders", label: "Senders", path: "push/senders" },
    ],
  },
  {
    key: "voice",
    label: "Voice",
    tabs: [
      { key: "voice", label: "Calls", path: "voice" },
      { key: "voice-senders", label: "Senders", path: "voice/senders" },
      { key: "voice-inbound", label: "Inbound calls", path: "voice/inbound" },
    ],
  },
  {
    key: "insights",
    label: "Insights",
    tabs: [
      { key: "analytics", label: "Analytics", path: "analytics" },
      { key: "costs", label: "Costs", path: "costs" },
    ],
  },
  {
    key: "connect",
    label: "Connect",
    tabs: [
      { key: "connect", label: "Connect", path: "connect" },
      { key: "playground", label: "Playground", path: "playground" },
    ],
  },
];

/** Single-workspace accounts keep the Instance group out of the sidebar; Settings still links to it. */
export function navGroups(showInstance: boolean, groups = NAV): NavGroup[] {
  return showInstance ? groups : groups.filter((g) => g.key !== "instance");
}

/** The hub and active tab for a project-relative path, visible in Live/Test. */
export function hubForPath(relPath: string, testMode: boolean): { hub: Hub; tab: HubTab; length: number } | null {
  const clean = relPath.replace(/\/+$/, "");
  let best: { hub: Hub; tab: HubTab; length: number } | null = null;
  for (const hub of HUBS) {
    for (const tab of hub.tabs) {
      if (tab.testOnly && !testMode) continue;
      if (clean !== tab.path && !clean.startsWith(tab.path + "/")) continue;
      if (!best || tab.path.length > best.length) best = { hub, tab, length: tab.path.length };
    }
  }
  return best;
}

/** The sidebar hub to highlight for a project-relative path (longest matching prefix). */
export function activeNavKey(relPath: string, groups: NavGroup[]): string | undefined {
  const clean = relPath.replace(/\/+$/, "");
  let best: { key: string; length: number } | undefined;
  for (const item of groups.flatMap((g) => g.items)) {
    const matches = item.match ?? [item.path];
    for (const prefix of matches) {
      if (clean === prefix || clean.startsWith(prefix + "/")) {
        if (!best || prefix.length > best.length) best = { key: item.key, length: prefix.length };
      }
    }
  }
  return best?.key;
}

/** Human label for a detail page's kind, keyed by the matched nav section. */
export function detailTitleKey(section: string): string | undefined {
  switch (section) {
    case "emails": return "Email";
    case "inbound": return "Inbound message";
    case "broadcasts": return "Broadcast";
    case "triggers": return "Trigger";
    case "webhooks": return "Webhook";
    case "domains": return "Domain";
    case "providers": return "Provider";
    case "providers/inbound": return "Inbound source";
    case "templates": return "Template";
    case "organizations": return "Organization";
    case "segments": return "Segment";
    case "verifications": return "Verification";
    case "playground": return "Playground";
    case "voice": return "Voice call";
    case "voice/senders": return "Voice senders";
    case "voice/inbound": return "Inbound voice calls";
    case "sms": return "SMS message";
    case "sms/conversations": return "SMS conversations";
    case "sms/senders": return "SMS senders";
    case "sms/templates": return "SMS templates";
    case "sms/broadcasts": return "SMS broadcasts";
    case "sms/inbound": return "Inbound SMS";
    case "push": return "Push message";
    case "push/subscriptions": return "Push subscriptions";
    case "push/senders": return "Push senders";
    case "projects": return "Project";
    case "routes": return "Route";
    case "contacts": return "Contact";
    case "events": return "Event";
    default: return undefined;
  }
}

/** Ids open their detail page: em_ -> emails, in_ -> inbound, bc_ -> broadcasts, trg_ -> triggers, sg_ -> segments, src_ -> providers (Inbound tab). Contacts have no detail page; ct_ opens the list. */
export function routeForId(id: string): string | null {
  if (/^em_[A-Za-z0-9]{4,}$/.test(id)) return `emails/${id}`;
  if (/^in_[A-Za-z0-9]{4,}$/.test(id)) return `inbound/${id}`;
  if (/^inr_[A-Za-z0-9]{4,}$/.test(id)) return `routes`;
  if (/^bc_[A-Za-z0-9]{4,}$/.test(id)) return `broadcasts/${id}`;
  if (/^trg_[A-Za-z0-9]{4,}$/.test(id)) return `triggers/${id}`;
  if (/^sg_[A-Za-z0-9]{4,}$/.test(id)) return `segments/${id}`;
  if (/^top_[A-Za-z0-9]{4,}$/.test(id)) return `segments?tab=topics`;
  if (/^we_[A-Za-z0-9]{4,}$/.test(id)) return `webhooks/${id}`;
  if (/^dom_[A-Za-z0-9]{4,}$/.test(id)) return `domains/${id}`;
  if (/^pv_[A-Za-z0-9]{4,}$/.test(id)) return `providers/${id}`;
  if (/^src_[A-Za-z0-9]{4,}$/.test(id)) return `providers/${id}?tab=inbound`;
  if (/^tp_[A-Za-z0-9]{4,}$/.test(id)) return `templates/${id}`;
  if (/^ev_[A-Za-z0-9]{4,}$/.test(id)) return `events?sel=${id}`;
  if (/^wd_[A-Za-z0-9]{4,}$/.test(id)) return `webhooks?d=${id}`;
  if (/^(smsnd|smss)_[A-Za-z0-9]{4,}$/.test(id)) return `sms/senders`;
  if (/^smsin_[A-Za-z0-9]{4,}$/.test(id)) return `sms/inbound`;
  if (/^smst_[A-Za-z0-9]{4,}$/.test(id)) return `sms/templates`;
  if (/^smsbc_[A-Za-z0-9]{4,}$/.test(id)) return `sms/broadcasts`;
  if (/^sms_[A-Za-z0-9]{4,}$/.test(id)) return `sms/${id}`;
  if (/^pushsub_[A-Za-z0-9]{4,}$/.test(id)) return `push/subscriptions`;
  if (/^push_[A-Za-z0-9]{4,}$/.test(id)) return `push/${id}`;
  if (/^ver_[A-Za-z0-9]{4,}$/.test(id)) return `verifications`;
  if (/^vc_[A-Za-z0-9]{4,}$/.test(id)) return `voice/${id}`;
  if (/^vcs_[A-Za-z0-9]{4,}$/.test(id)) return `voice/senders`;
  if (/^vcin_[A-Za-z0-9]{4,}$/.test(id)) return `voice/inbound`;
  if (/^ct_[A-Za-z0-9]{4,}$/.test(id)) return `contacts`;
  if (/^org_[A-Za-z0-9]{4,}$/.test(id)) return `organizations/${id}`;
  return null;
}
