import { Ban, FlaskConical, FolderGit2, Globe, Inbox, KeyRound, LayoutDashboard, LayoutTemplate, ScrollText, Send, Server, Settings as SettingsIcon, Webhook, type LucideIcon } from "lucide-react";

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
export const NAV: { label?: string; items: NavItem[] }[] = [
  { items: [{ key: "overview", label: "Overview", path: "overview", icon: LayoutDashboard, hotkey: "o" }] },
  {
    label: "Mail",
    items: [
      { key: "emails", label: "Emails", path: "emails", icon: Send, hotkey: "e" },
      { key: "inbound", label: "Inbound", path: "inbound", icon: Inbox, hotkey: "i" },
      { key: "templates", label: "Templates", path: "templates", icon: LayoutTemplate, hotkey: "t" },
      // Test mode only (ui.md sections 1.1, 3.18); sidebar and palette hide it in Live.
      { key: "sandbox", label: "Sandbox", path: "sandbox", icon: FlaskConical, hotkey: "" },
    ],
  },
  {
    label: "Deliverability",
    items: [
      { key: "domains", label: "Domains", path: "domains", icon: Globe, hotkey: "d" },
      { key: "providers", label: "Providers", path: "providers", icon: Server, hotkey: "v" },
      // G S in ui.md section 1.1 is Settings on main's nav; suppressions takes G U.
      { key: "suppressions", label: "Suppressions", path: "suppressions", icon: Ban, hotkey: "u" },
    ],
  },
  {
    label: "Deliverability",
    items: [
      { key: "domains", label: "Domains", path: "domains", icon: Globe, hotkey: "d" },
      { key: "providers", label: "Providers", path: "providers", icon: Server, hotkey: "v" },
    ],
  },
  {
    label: "Developers",
    items: [
      { key: "api-keys", label: "API keys", path: "api-keys", icon: KeyRound, hotkey: "k" },
      { key: "webhooks", label: "Webhooks", path: "webhooks", icon: Webhook, hotkey: "w" },
      { key: "events", label: "Event log", path: "events", icon: ScrollText, hotkey: "l" },
      { key: "settings", label: "Settings", path: "settings", icon: SettingsIcon, hotkey: "s" },
    ],
  },
  { label: "Instance", items: [{ key: "projects", label: "Projects", path: "projects", icon: FolderGit2, hotkey: "p" }] },
];

export const ALL_NAV = NAV.flatMap((g) => g.items);

/** Ids open their detail page (or the screen whose inspector shows them): em_ -> emails, in_ -> inbound, we_ -> webhooks, dom_ -> domains, pv_ -> providers, ev_ -> the event inspector, wd_ -> the delivery inspector. */
/** Ids open their detail page: em_ -> emails, in_ -> inbound, src_ -> providers (Inbound tab). */
export function routeForId(id: string): string | null {
  if (/^em_[A-Za-z0-9]{4,}$/.test(id)) return `emails/${id}`;
  if (/^in_[A-Za-z0-9]{4,}$/.test(id)) return `inbound/${id}`;
  if (/^we_[A-Za-z0-9]{4,}$/.test(id)) return `webhooks/${id}`;
  if (/^dom_[A-Za-z0-9]{4,}$/.test(id)) return `domains/${id}`;
  if (/^pv_[A-Za-z0-9]{4,}$/.test(id)) return `providers/${id}`;
  if (/^src_[A-Za-z0-9]{4,}$/.test(id)) return `providers/${id}?tab=inbound`;
  if (/^tp_[A-Za-z0-9]{4,}$/.test(id)) return `templates/${id}`;
  if (/^pv_[A-Za-z0-9]{4,}$/.test(id)) return `providers/${id}`;
  if (/^ev_[A-Za-z0-9]{4,}$/.test(id)) return `events?sel=${id}`;
  if (/^wd_[A-Za-z0-9]{4,}$/.test(id)) return `webhooks?d=${id}`;
  return null;
}
