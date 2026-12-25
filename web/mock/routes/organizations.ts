import type { ProjectStore } from "../data.ts";
import type { MockOrg, Route, S } from "../shared.ts";
import { iso, me, newId, stores } from "../data.ts";
import { HttpError, MEMBER_ROLES, field, isAdminRole, isObj, knownUser, mockOrgs, orgDetail, orgForSession, orgsForSession, personalProjectFor, projectsForSession, readJson, signedOut, storeFor } from "../shared.ts";
import { randomBytes } from "node:crypto";

export const routes: Route[] = [
  ["POST", /^\/v1\/organizations$/, async (_m, req) => {
    const body = await readJson(req);
    const name = isObj(body) && typeof field(body, "name") === "string" ? String(field(body, "name")).trim() : "";
    if (!name || name.length > 120) throw new HttpError(400, "invalid_request", "Name must be 1 to 120 characters.");
    const org = { id: newId("org_"), name, role: "owner" as const, created_at: iso(Date.now()), monthly_message_limit: 0 };
    const personal = personalProjectFor(req);
    mockOrgs.push({ ...org, ...(personal ? { personal: personal.project.slug } : {}), members: [{ user_id: me.user.id, name: me.user.name, email: me.user.email, role: "owner" as const, joined_at: org.created_at }], projects: [] });
    return [201, org];
  }],
  ["GET", /^\/v1\/organizations$/, (_m, req) => [200, { organizations: orgsForSession(req).map(({ members: _members, projects: _projects, personal: _personal, ...o }) => o) }]],
  ["GET", /^\/v1\/organizations\/([\w-]+)$/, ([, id = ""], req) => [200, orgDetail(orgForSession(req, id))]],
  ["PATCH", /^\/v1\/organizations\/([\w-]+)$/, async ([, id = ""], req) => {
    const org = orgForSession(req, id);
    const body = await readJson(req);
    const limit = isObj(body) ? field(body, "monthly_message_limit") : undefined;
    if (typeof limit !== "number" || !Number.isInteger(limit) || limit < 0 || limit > 100000000) {
      throw new HttpError(400, "invalid_request", "monthly_message_limit must be an integer between 0 and 100000000.");
    }
    org.monthly_message_limit = limit;
    return [200, { id: org.id, name: org.name, role: org.role, created_at: org.created_at, monthly_message_limit: limit }];
  }],
  ["POST", /^\/v1\/organizations\/([\w-]+)\/members$/, async ([, id = ""], req) => {
    const org = orgForSession(req, id);
    if (org.role === "member") throw new HttpError(403, "forbidden", "Only organization owners and admins may add members.");
    const body = await readJson(req);
    const email = isObj(body) && typeof field(body, "email") === "string" ? String(field(body, "email")).trim().toLowerCase() : "";
    if (!/^[^@\s]+@[^@\s]+\.[^@\s]+$/.test(email)) throw new HttpError(400, "invalid_request", "A valid email is required.");
    const role = isObj(body) && typeof field(body, "role") === "string" ? String(field(body, "role")).trim().toLowerCase() : "";
    const effective = role === "" ? "member" : role;
    if (!["owner", "admin", "member"].includes(effective)) throw new HttpError(400, "invalid_request", "Role must be owner, admin, or member.");
    if (effective === "owner" && org.role !== "owner") throw new HttpError(403, "forbidden", "Only an owner may grant the owner role.");
    const user = knownUser(email);
    if (!user) throw new HttpError(404, "user_not_found", "No account with that email.");
    let m = org.members.find((x) => x.email.toLowerCase() === email);
    if (!m) {
      // SAFETY: the includes check above proves effective is a valid OrganizationMember role.
      m = { ...user, role: effective as MockOrg["role"], joined_at: iso(Date.now()) };
      org.members.push(m);
    }
    // SAFETY: the includes check above proves effective is a valid OrganizationMember role.
    m.role = effective as MockOrg["role"];
    // The real handler answers without joined_at; the stored row keeps it for the detail list.
    return [200, { user_id: m.user_id, email: m.email, name: m.name, role: m.role }];
  }],
  ["DELETE", /^\/v1\/organizations\/([\w-]+)\/members\/([\w-]+)$/, ([, id = "", uid = ""], req) => {
    const org = orgForSession(req, id);
    if (org.role === "member") throw new HttpError(403, "forbidden", "Only organization owners and admins may remove members.");
    const m = org.members.find((x) => x.user_id === uid);
    if (!m) throw new HttpError(404, "member_not_found", "No such member in this organization.");
    if (m.role === "owner" && org.members.filter((x) => x.role === "owner").length === 1) throw new HttpError(409, "last_owner", "The organization must keep an owner.");
    org.members = org.members.filter((x) => x.user_id !== uid);
    return [204, "", "text/plain"];
  }],
  ["POST", /^\/v1\/organizations\/([\w-]+)\/projects$/, async ([, id = ""], req) => {
    const org = orgForSession(req, id);
    if (org.role === "member") throw new HttpError(403, "forbidden", "Only organization owners and admins may group projects.");
    const body = await readJson(req);
    const pid = isObj(body) && typeof field(body, "project_id") === "string" ? String(field(body, "project_id")) : "";
    if (pid.trim() === "") throw new HttpError(400, "invalid_request", "project_id is required.");
    const proj = projectsForSession(req).find((x) => x.id === pid);
    if (!proj) throw new HttpError(404, "project_not_found", "No such project, or it is not yours to group.");
    // projects.organization_id is a single column on the real server: grouping moves the project.
    for (const other of mockOrgs) other.projects = other.projects.filter((x) => x.id !== pid);
    org.projects.push({ id: proj.id, slug: proj.slug, name: proj.name, created_at: // SAFETY: Me projects may carry created_at; absent falls back to now.
      (proj as { created_at?: string }).created_at ?? iso(Date.now()) });
    return [204, "", "text/plain"];
  }],
  ["DELETE", /^\/v1\/organizations\/([\w-]+)\/projects\/([\w-]+)$/, ([, id = "", pid = ""], req) => {
    const org = orgForSession(req, id);
    if (org.role === "member") throw new HttpError(403, "forbidden", "Only organization owners and admins may group projects.");
    if (!org.projects.some((x) => x.id === pid)) throw new HttpError(404, "project_not_found", "That project is not grouped in this organization.");
    org.projects = org.projects.filter((x) => x.id !== pid);
    return [204, "", "text/plain"];
  }],
  ["GET", /^\/v1\/members$/, (_m, req) => [200, { data: storeFor(req).members }]],
  ["PATCH", /^\/v1\/members\/([\w-]+)$/, async ([, id = ""], req) => {
    const s = storeFor(req);
    const body = await readJson(req);
    const role = isObj(body) ? field(body, "role") : undefined;
    if (typeof role !== "string" || !MEMBER_ROLES.includes(role)) throw new HttpError(400, "invalid_request", "role must be one of owner, admin, developer, viewer.");
    const m = s.members.find((x) => x.id === id);
    if (!m) throw new HttpError(404, "member_not_found", `No member with id ${id} in this project.`);
    if (id === me.user.id) throw new HttpError(400, "cannot_change_own_role", "You cannot change your own role.");
    if (!isAdminRole(s.project.role)) throw new HttpError(403, "forbidden", "Only project admins and owners can change roles.");
    if ((m.role === "owner" || role === "owner") && s.project.role !== "owner") throw new HttpError(403, "forbidden", "Only owners can grant or change the owner role.");
    if (m.role === "owner" && role !== "owner" && s.members.filter((x) => x.role === "owner").length === 1) throw new HttpError(409, "last_owner", "The last owner cannot be demoted.");
    // SAFETY: the includes check above proves role is one of the four Member roles.
    m.role = role as S["Member"]["role"];
    return [200, m];
  }],
  ["DELETE", /^\/v1\/members\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    const m = s.members.find((x) => x.id === id);
    if (!m) throw new HttpError(404, "member_not_found", `No member with id ${id} in this project.`);
    if (id === me.user.id) throw new HttpError(400, "cannot_remove_self", "You cannot remove yourself; ask another member to remove you.");
    if (!isAdminRole(s.project.role)) throw new HttpError(403, "forbidden", "Only project admins and owners can remove members.");
    if (m.role === "owner" && s.project.role !== "owner") throw new HttpError(403, "forbidden", "Only owners can remove owners.");
    if (m.role === "owner" && s.members.filter((x) => x.role === "owner").length === 1) throw new HttpError(409, "last_owner", "The last owner cannot be removed.");
    s.members = s.members.filter((x) => x.id !== id);
    return [204, "", "text/plain"];
  }],
  ["GET", /^\/v1\/invites$/, (_m, req) => {
    const s = storeFor(req);
    if (!isAdminRole(s.project.role)) throw new HttpError(403, "forbidden", "Only project admins and owners can list invites.");
    const now = Date.now();
    return [200, { data: s.invites.filter((i) => Date.parse(i.expires_at) > now) }];
  }],
  ["POST", /^\/v1\/invites$/, async (_m, req) => {
    const s = storeFor(req);
    if (!isAdminRole(s.project.role)) throw new HttpError(403, "forbidden", "Only project admins and owners can invite people.");
    const body = await readJson(req);
    const email = isObj(body) && typeof field(body, "email") === "string" ? String(field(body, "email")).trim().toLowerCase() : "";
    const role = isObj(body) ? field(body, "role") : undefined;
    if (!/^[^@\s]+@[^@\s]+\.[^@\s]+$/.test(email) || typeof role !== "string" || !MEMBER_ROLES.includes(role)) {
      throw new HttpError(400, "invalid_request", "A valid email and a role (owner, admin, developer, viewer) are required.");
    }
    if (role === "owner" && s.project.role !== "owner") throw new HttpError(403, "forbidden", "Only owners can invite owners.");
    if (s.members.some((m) => m.email.toLowerCase() === email)) throw new HttpError(409, "already_member", `${email} is already a member of this project.`);
    const now = Date.now();
    if (s.invites.some((i) => i.email.toLowerCase() === email && Date.parse(i.expires_at) > now)) throw new HttpError(409, "invite_exists", `${email} already has a pending invite. Revoke it first, or let it expire.`);
    // SAFETY: the includes check above proves role is one of the four Member roles.
    const inv: S["Invite"] = { id: newId("inv_"), email, role: role as S["Member"]["role"], expires_at: new Date(now + 7 * 24 * 60 * 60 * 1000).toISOString(), created_at: new Date(now).toISOString() };
    s.invites = [...s.invites.filter((i) => i.email.toLowerCase() !== email), inv];
    const token = randomBytes(32).toString("base64url");
    s.inviteTokens.set(token, inv.id);
    return [201, { ...inv, token }];
  }],
  ["DELETE", /^\/v1\/invites\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    if (!isAdminRole(s.project.role)) throw new HttpError(403, "forbidden", "Only project admins and owners can revoke invites.");
    const inv = s.invites.find((i) => i.id === id && Date.parse(i.expires_at) > Date.now());
    if (!inv) throw new HttpError(404, "invite_not_found", `No pending invite with id ${id} in this project.`);
    s.invites = s.invites.filter((i) => i.id !== id);
    for (const [tok, invId] of s.inviteTokens) {
      if (invId === id) s.inviteTokens.delete(tok);
    }
    return [204, "", "text/plain"];
  }],
  // Mirrors the real handler: the token is the credential. Signed in (the
  // mock's sam.ortiz) joins the existing account when the emails match;
  // signed out (herald_mock_state=out) creates the account from name and
  // password. Unknown, revoked (mapping gone) and expired tokens all
  // answer the same invalid_invite, so the response is not an oracle.
  ["POST", /^\/v1\/invites\/accept$/, async (_m, req) => {
    const body = await readJson(req);
    const token = isObj(body) && typeof field(body, "token") === "string" ? field(body, "token") : "";
    if (typeof token !== "string" || token === "" || token.length > 256) throw new HttpError(400, "invalid_request", "An invite token is required.");
    let hit: ProjectStore | undefined;
    let inv: S["Invite"] | undefined;
    for (const s of stores.values()) {
      const id = s.inviteTokens.get(token);
      inv = id === undefined ? undefined : s.invites.find((i) => i.id === id);
      if (inv) {
        hit = s;
        break;
      }
    }
    if (!hit || !inv || Date.parse(inv.expires_at) <= Date.now()) throw new HttpError(400, "invalid_invite", "This invite link is not valid or has expired.");
    const consume = () => {
      hit.invites = hit.invites.filter((i) => i.id !== inv.id);
      hit.inviteTokens.delete(token);
    };
    if (!signedOut(req)) {
      if (inv.email.toLowerCase() !== me.user.email.toLowerCase()) throw new HttpError(403, "invite_email_mismatch", `This invite is for ${inv.email}. Sign in as that user to accept it.`);
      consume();
      if (!hit.members.some((m) => m.email.toLowerCase() === inv.email.toLowerCase())) {
        hit.members.push({ id: me.user.id, name: me.user.name, email: inv.email, role: inv.role, created_at: iso(Date.now()) });
      }
      return [200, me];
    }
    const rawName = isObj(body) ? field(body, "name") : undefined;
    const rawPassword = isObj(body) ? field(body, "password") : undefined;
    const name = typeof rawName === "string" ? rawName.trim() : "";
    const password = typeof rawPassword === "string" ? rawPassword : "";
    if (name === "" || [...name].length > 120 || [...password].length < 12 || [...password].length > 1024) {
      throw new HttpError(400, "invalid_request", "A name and a password of 12 to 1024 characters are required to create your account, or sign in as the invited user.");
    }
    if (inv.email.toLowerCase() === me.user.email.toLowerCase()) throw new HttpError(409, "email_taken", "An account with this email already exists. Sign in as that account and accept the invite again.");
    consume();
    const user = { id: newId("usr_"), name, email: inv.email, created_at: iso(Date.now()) };
    if (!hit.members.some((m) => m.email.toLowerCase() === inv.email.toLowerCase())) {
      hit.members.push({ id: user.id, name, email: inv.email, role: inv.role, created_at: iso(Date.now()) });
    }
    return [201, { user, projects: [{ ...hit.project, role: inv.role }] } satisfies S["Me"]];
  }],
];
