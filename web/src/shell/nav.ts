import { Ban, Filter, Globe, Inbox, LayoutDashboard, Send, Share2, Webhook, Zap, type LucideIcon } from "lucide-react";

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
    label: "Audience",
    items: [
      { key: "segments", label: "Segments & topics", path: "segments", icon: Filter, hotkey: "a" },
      { key: "broadcasts", label: "Broadcasts", path: "broadcasts", icon: Share2, hotkey: "b" },
      { key: "triggers", label: "Triggers", path: "triggers", icon: Zap, hotkey: "t" },
    ],
  },
  {
    label: "Deliverability",
    items: [
      { key: "domains", label: "Domains", path: "domains", icon: Globe, hotkey: "d" },
      { key: "suppressions", label: "Suppressions", path: "suppressions", icon: Ban, hotkey: "s" },
    ],
  },
  { label: "Developers", items: [{ key: "webhooks", label: "Webhooks", path: "webhooks", icon: Webhook, hotkey: "w" }] },
];

export const ALL_NAV = NAV.flatMap((g) => g.items);

/** Ids open their detail page: em_ -> emails, in_ -> inbound, bc_ -> broadcasts, trg_ -> triggers, sg_ -> segments. */
export function routeForId(id: string): string | null {
  if (/^em_[A-Za-z0-9]{4,}$/.test(id)) return `emails/${id}`;
  if (/^in_[A-Za-z0-9]{4,}$/.test(id)) return `inbound/${id}`;
  if (/^bc_[A-Za-z0-9]{4,}$/.test(id)) return `broadcasts/${id}`;
  if (/^trg_[A-Za-z0-9]{4,}$/.test(id)) return `triggers/${id}`;
  if (/^sg_[A-Za-z0-9]{4,}$/.test(id)) return `segments/${id}`;
  if (/^top_[A-Za-z0-9]{4,}$/.test(id)) return `segments?tab=topics`;
  if (/^we_[A-Za-z0-9]{4,}$/.test(id)) return `webhooks/${id}`;
  if (/^dom_[A-Za-z0-9]{4,}$/.test(id)) return `domains/${id}`;
  return null;
}
