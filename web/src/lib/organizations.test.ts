// @vitest-environment node
import { describe, expect, it } from "vitest";

import type { Schemas } from "@/api/client";

import { canManageOrg, canManageOrgMember, orgNameValid, projectOrgIndex, ungroupedProjects } from "./organizations";

type OrgDetail = Schemas["OrganizationDetail"];
const proj = (id: string) => ({ id, slug: id, name: id, created_at: "2026-01-01T00:00:00Z" });
const detail = (id: string, name: string, projects: OrgDetail["projects"]): OrgDetail => ({
  id,
  name,
  role: "owner",
  created_at: "2026-01-01T00:00:00Z",
  projects,
  members: [],
});
const member = (user_id: string, role: Schemas["OrganizationMember"]["role"]): Schemas["OrganizationMember"] => ({
  user_id,
  name: user_id,
  email: `${user_id}@example.com`,
  role,
});

describe("orgNameValid", () => {
  it("accepts 1 to 120 trimmed characters, refuses empty and longer", () => {
    expect(orgNameValid(" Acme Agency ")).toBe(true);
    expect(orgNameValid("")).toBe(false);
    expect(orgNameValid("   ")).toBe(false);
    expect(orgNameValid("x".repeat(120))).toBe(true);
    expect(orgNameValid("x".repeat(121))).toBe(false);
  });
});

describe("canManageOrg / canManageOrgMember", () => {
  it("only owners and admins manage; owners alone manage owners; nobody manages themselves", () => {
    expect(canManageOrg("owner")).toBe(true);
    expect(canManageOrg("admin")).toBe(true);
    expect(canManageOrg("member")).toBe(false);
    expect(canManageOrgMember("admin", "usr_me", member("usr_a", "member"))).toBe(true);
    expect(canManageOrgMember("admin", "usr_me", member("usr_o", "owner"))).toBe(false);
    expect(canManageOrgMember("owner", "usr_me", member("usr_o", "owner"))).toBe(true);
    expect(canManageOrgMember("owner", "usr_me", member("usr_me", "owner"))).toBe(false);
    expect(canManageOrgMember("member", "usr_me", member("usr_a", "member"))).toBe(false);
  });
});

describe("projectOrgIndex", () => {
  it("maps each grouped project to its organization, first org wins", () => {
    const idx = projectOrgIndex([
      detail("org_1", "Acme Agency", [proj("prj_1"), proj("prj_2")]),
      detail("org_2", "Other", [proj("prj_1"), proj("prj_3")]),
    ]);
    expect(idx.get("prj_1")).toEqual({ orgId: "org_1", orgName: "Acme Agency" });
    expect(idx.get("prj_3")).toEqual({ orgId: "org_2", orgName: "Other" });
    expect(idx.has("prj_9")).toBe(false);
  });
});

describe("ungroupedProjects", () => {
  it("drops projects already grouped in the organization", () => {
    const mine = [{ id: "prj_1" }, { id: "prj_2" }, { id: "prj_3" }];
    expect(ungroupedProjects(mine, [proj("prj_2")]).map((p) => p.id)).toEqual(["prj_1", "prj_3"]);
    expect(ungroupedProjects(mine, [])).toHaveLength(3);
  });
});
