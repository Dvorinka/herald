import { Globe, Inbox, LayoutDashboard, Send, Server, Webhook, type LucideIcon } from "lucide-react";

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
    ],
  },
  {
    label: "Deliverability",
    items: [
      { key: "domains", label: "Domains", path: "domains", icon: Globe, hotkey: "d" },
      { key: "providers", label: "Providers", path: "providers", icon: Server, hotkey: "p" },
    ],
  },
  { label: "Developers", items: [{ key: "webhooks", label: "Webhooks", path: "webhooks", icon: Webhook, hotkey: "w" }] },
];

export const ALL_NAV = NAV.flatMap((g) => g.items);

/** Ids open their detail page: em_ -> emails, in_ -> inbound, src_ -> providers (Inbound tab). */
export function routeForId(id: string): string | null {
  if (/^em_[A-Za-z0-9]{4,}$/.test(id)) return `emails/${id}`;
  if (/^in_[A-Za-z0-9]{4,}$/.test(id)) return `inbound/${id}`;
  if (/^we_[A-Za-z0-9]{4,}$/.test(id)) return `webhooks/${id}`;
  if (/^dom_[A-Za-z0-9]{4,}$/.test(id)) return `domains/${id}`;
  if (/^pv_[A-Za-z0-9]{4,}$/.test(id)) return `providers/${id}`;
  if (/^src_[A-Za-z0-9]{4,}$/.test(id)) return `providers/${id}?tab=inbound`;
  return null;
}
