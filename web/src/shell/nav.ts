import { Ban, Bell, BellRing, Building2, Cable, ChartColumn, Coins, Filter, FlaskConical, FolderGit2, Globe, Inbox, KeyRound, LayoutDashboard, LayoutTemplate, MessagesSquare, MessageSquareText, PhoneCall, PhoneIncoming, PhoneOutgoing, Route, ScrollText, Search, Send, Server, Settings as SettingsIcon, Share2, ShieldCheck, Smartphone, Terminal, Users, Webhook, Zap, type LucideIcon } from "lucide-react";

export interface NavItem {
  key: string;
  label: string;
  path: string;
  icon: LucideIcon;
  /** Second key of the G + letter shortcut. */
  hotkey: string;
}

// Only screens that exist. ui.md lists the rest of the IA; each appears here
// when its API and screen land.
export interface NavGroup {
  key?: string;
  label?: string;
  items: NavItem[];
}

export const NAV: NavGroup[] = [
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

export const ALL_NAV = NAV.flatMap((g) => g.items);

/** Single-workspace accounts keep the Instance group out of the sidebar; Settings still links to it. */
export function navGroups(showInstance: boolean): NavGroup[] {
  return showInstance ? NAV : NAV.filter((g) => g.key !== "instance");
}

/** Ids open their detail page (or the screen whose inspector shows them): em_ -> emails, in_ -> inbound, we_ -> webhooks, dom_ -> domains, pv_ -> providers, ev_ -> the event inspector, wd_ -> the delivery inspector. */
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
