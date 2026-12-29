import { ALL_NAV, NAV, activeNavKey } from "@/shell/nav";
import type { Tincture } from "@/lib/status";
import type { LucideIcon } from "lucide-react";

/** Heraldic lines of partition; each section's banner ends in its own. */
export type Line = "wavy" | "engrailed" | "indented" | "embattled" | "potenty" | "plain";

export interface Section {
  key: string;
  icon: LucideIcon | null;
  tincture: Tincture;
  line: Line;
}

// Gules is left out on purpose: red only ever means something went wrong.
const ARMS = {
  emails: { tincture: "azure", line: "wavy" },
  contacts: { tincture: "purpure", line: "engrailed" },
  sms: { tincture: "vert", line: "indented" },
  push: { tincture: "vert", line: "indented" },
  voice: { tincture: "vert", line: "indented" },
  domains: { tincture: "or", line: "embattled" },
  providers: { tincture: "or", line: "embattled" },
  suppressions: { tincture: "or", line: "embattled" },
  analytics: { tincture: "or", line: "embattled" },
} satisfies Record<string, { tincture: Tincture; line: Line }>;

const flies = (hub: string): hub is keyof typeof ARMS => Object.hasOwn(ARMS, hub);

/** The arms a project path flies: its hub's tincture and line, its own page's icon. */
export function sectionFor(pathname: string): Section {
  const rel = pathname.replace(/^\/p\/[^/]+\/?/, "").replace(/\/+$/, "");
  const hub = activeNavKey(rel, NAV) ?? "";
  const page = activeNavKey(rel, [{ items: ALL_NAV }]);
  return { key: hub, icon: ALL_NAV.find((it) => it.key === page)?.icon ?? null, ...(flies(hub) ? ARMS[hub] : { tincture: "sable", line: "potenty" }) };
}
