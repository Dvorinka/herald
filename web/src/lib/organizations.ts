import type { Schemas } from "@/api/client";

export type OrgRole = Schemas["Organization"]["role"];
export type OrgMember = Schemas["OrganizationMember"];
type OrgDetail = Schemas["OrganizationDetail"];
type OrgProject = OrgDetail["projects"][number];

/** The API's name rule (1 to 120 characters after trimming), mirrored so the form can refuse first. */
export function orgNameValid(name: string): boolean {
  const n = name.trim();
  return n !== "" && [...n].length <= 120;
}

/** Owners and admins add/remove members and group projects; plain members only read. */
export function canManageOrg(role: string): boolean {
  return role === "owner" || role === "admin";
}

/** Mirrors the project Members tab: owners/admins manage members, owners alone manage owners, nobody manages themselves. */
export function canManageOrgMember(callerRole: string, selfId: string, member: OrgMember): boolean {
  if (member.user_id === selfId) return false;
  if (!canManageOrg(callerRole)) return false;
  return member.role !== "owner" || callerRole === "owner";
}

/** project id -> the organization grouping it, from the details the API returns. A project in several orgs keeps the first. */
export function projectOrgIndex(details: OrgDetail[]): Map<string, { orgId: string; orgName: string }> {
  const out = new Map<string, { orgId: string; orgName: string }>();
  for (const d of details) {
    for (const p of d.projects) {
      if (!out.has(p.id)) out.set(p.id, { orgId: d.id, orgName: d.name });
    }
  }
  return out;
}

/** The caller's projects not yet grouped in this organization (the assign picker). */
export function ungroupedProjects<T extends { id: string }>(mine: readonly T[], grouped: readonly OrgProject[]): T[] {
  const groupedIds = new Set(grouped.map((p) => p.id));
  return mine.filter((p) => !groupedIds.has(p.id));
}
