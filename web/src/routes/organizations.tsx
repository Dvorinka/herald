import { Select } from "@/components/ui/select";
import { ExternalLink, Plus, Trash2 } from "lucide-react";
import { useState, type FormEvent } from "react";
import { Link, useParams } from "react-router";
import { toast } from "sonner";

import { ApiError, type Schemas } from "@/api/client";
import { useMe } from "@/api/queries/auth";
import { useAddOrganizationMember, useAssignOrganizationProject, useCreateOrganization, useOrganization, useOrganizations, useRemoveOrganizationMember, useUnassignOrganizationProject, useUpdateOrganizationQuota } from "@/api/queries/organizations";
import { CopyButton } from "@/components/brand/copy-button";
import { Arms } from "@/components/brand/marks";
import { CurlButton, Empty, ErrorState, Loading, PageHead } from "@/components/common";
import { Crumb, Plaque } from "@/components/detail";
import { Button, buttonVariants } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { formatNumber, formatRelative } from "@/lib/format";
import { getLocale, t, tText, useLocale } from "@/lib/i18n";
import { canManageOrg, canManageOrgMember, orgNameValid, ungroupedProjects, type OrgMember, type OrgRole } from "@/lib/organizations";
import { useProject } from "@/lib/project";

const ORG_ROLES: { value: OrgRole; label: string }[] = [
  { value: "owner", label: "Owner" },
  { value: "admin", label: "Admin" },
  { value: "member", label: "Member" },
];
const roleSelectClass = "h-10 w-full min-w-0 rounded-md border border-border-strong bg-bg px-3 text-md text-fg";
const created = (iso: string) =>
  new Date(iso).toLocaleDateString(getLocale() === "cs" ? "cs-CZ" : "en-GB", { day: "numeric", month: "short", year: "numeric" });
const fail = (title: string) => (err: Error) =>
  toast.error(title, { description: err instanceof ApiError ? err.message : t("The request failed.") });

function OrgList({ project }: { project: string }) {
  useLocale();
  const orgs = useOrganizations();
  const create = useCreateOrganization();
  const [name, setName] = useState("");

  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (!orgNameValid(name) || create.isPending) return;
    create.mutate(name.trim(), {
      onSuccess: (org) => {
        setName("");
        toast.success(t("Organization created"), { description: t("{name} - you are its owner.", { name: org.name }) });
      },
      onError: fail(t("Could not create the organization")),
    });
  };

  if (orgs.isError) return <ErrorState error={orgs.error} retry={() => void orgs.refetch()} />;
  if (!orgs.data) return <Loading rows={3} />;
  const list = orgs.data.organizations;

  return (
    <>
      <div data-testid="organizations-list" className="grid gap-3">
        {list.length === 0 ? (
          <Empty title={t("No organizations yet")}>
            <p>{t("An organization groups projects for an agency or team. Create one below; its projects keep their own members, keys and mail.")}</p>
          </Empty>
        ) : (
          list.map((o) => (
            <div className="card record" data-testid="organization-row" key={o.id}>
              <div className="record-plate"><Arms name={o.name} /></div>
              <div className="min-w-0">
                <div className="eyebrow-st">
                  <Link className="link inline-flex min-h-6 items-center font-semibold" to={`/p/${project}/organizations/${o.id}`}>{o.name}</Link>
                  <span className="pill capitalize">{tText(o.role)}</span>
                  <span className="subtle text-sm">{t("created {when}", { when: created(o.created_at) })}</span>
                </div>
                <p className="subtle mono mt-1 inline-flex items-center gap-1 text-sm">{o.id}<CopyButton value={o.id} label={t("Copy organization id")} /></p>
              </div>
              <div className="actions">
                <Link to={`/p/${project}/organizations/${o.id}`} className={buttonVariants({ variant: "secondary", size: "sm" })}>
                  {t("Open")} <ExternalLink size={14} />
                </Link>
              </div>
            </div>
          ))
        )}
      </div>
      <section className="section" aria-label={t("New organization")}>
        <div className="section-head"><h2>{t("New organization")}</h2></div>
        <form onSubmit={submit} className="askbar" data-testid="create-organization-form">
          <div className="field">
            <Label htmlFor="org-name">{t("Name")}</Label>
            <Input id="org-name" data-testid="org-name" value={name} onChange={(e) => setName(e.target.value)} placeholder="Acme Agency" maxLength={120} aria-invalid={name !== "" && !orgNameValid(name)} />
          </div>
          <div className="actions">
            <Button type="submit" disabled={!orgNameValid(name) || create.isPending} data-testid="create-organization">
              <Plus size={16} /> {t("Create organization")}
            </Button>
          </div>
          {name !== "" && !orgNameValid(name) && <p role="alert" className="field-help">{t("Name must be 1 to 120 characters.")}</p>}
        </form>
      </section>
    </>
  );
}

function OrgProjectRow({ orgId, project: p, manage }: { orgId: string; project: Schemas["OrganizationDetail"]["projects"][number]; manage: boolean }) {
  useLocale();
  const unassign = useUnassignOrganizationProject(orgId);
  const [confirm, setConfirm] = useState(false);
  return (
    <div className="card record" data-testid="org-project-row">
      <div className="record-plate"><Arms name={p.slug} /></div>
      <div className="min-w-0">
        <div className="eyebrow-st">
          <span className="font-mono text-sm">{p.slug}</span>
          <span className="subtle text-sm">{p.name}</span>
          <span className="subtle text-sm">{t("created {when}", { when: created(p.created_at) })}</span>
        </div>
      </div>
      <div className="actions">
        <Link to={`/p/${p.slug}/overview`} className={buttonVariants({ variant: "secondary", size: "sm" })}>
          {t("Open")} <ExternalLink size={14} />
        </Link>
        {manage &&
          (confirm ? (
            <Button
              variant="danger"
              size="sm"
              disabled={unassign.isPending}
              data-testid={`confirm-unassign-${p.id}`}
              onClick={() =>
                unassign.mutate(p.id, {
                  onSuccess: () => toast.success(t("Project ungrouped"), { description: t("{name} is no longer in this organization.", { name: p.name }) }),
                  onError: fail(t("Could not ungroup the project")),
                })
              }
            >
              <Trash2 size={14} /> {unassign.isPending ? t("Ungrouping") : t("Confirm ungroup")}
            </Button>
          ) : (
            <Button variant="secondary" size="sm" onClick={() => setConfirm(true)} data-testid={`unassign-project-${p.id}`}>
              {t("Ungroup")}
            </Button>
          ))}
      </div>
    </div>
  );
}

function OrgMemberRow({ orgId, member, callerRole, selfId }: { orgId: string; member: OrgMember; callerRole: string; selfId: string }) {
  useLocale();
  const remove = useRemoveOrganizationMember(orgId);
  const [confirm, setConfirm] = useState(false);
  const manage = canManageOrgMember(callerRole, selfId, member);
  return (
    <tr className="member-row">
      <td data-label={t("Member")}>
        <div>{member.name}{member.user_id === selfId && <> <span className="tag">{t("You")}</span></>}</div>
        <div className="subtle mono truncate">{member.email}</div>
      </td>
      <td data-label={t("Role")} className="capitalize">{tText(member.role)}</td>
      <td data-label={t("Joined")} data-sm="hide" className="whitespace-nowrap">
        {member.joined_at ? <time title={member.joined_at}>{formatRelative(member.joined_at)}</time> : "-"}
      </td>
      <td data-label="">
        {manage &&
          (confirm ? (
            <Button
              variant="danger"
              disabled={remove.isPending}
              data-testid={`confirm-remove-org-member-${member.user_id}`}
              onClick={() =>
                remove.mutate(member.user_id, {
                  onSuccess: () => toast.success(t("Member removed"), { description: t("{email} is no longer in this organization.", { email: member.email }) }),
                  onError: fail(t("Could not remove the member")),
                })
              }
            >
              <Trash2 /> {remove.isPending ? t("Removing") : t("Confirm remove")}
            </Button>
          ) : (
            <Button variant="secondary" onClick={() => setConfirm(true)} data-testid={`remove-org-member-${member.user_id}`}>
              {t("Remove")}
            </Button>
          ))}
      </td>
    </tr>
  );
}

function OrgDetail({ id }: { id: string }) {
  useLocale();
  const project = useProject();
  const me = useMe();
  const detail = useOrganization(id);
  const addMember = useAddOrganizationMember(id);
  const assign = useAssignOrganizationProject(id);
  const updateQuota = useUpdateOrganizationQuota(id);
  const [quotaText, setQuotaText] = useState<string | null>(null);
  const [email, setEmail] = useState("");
  const [role, setRole] = useState<OrgRole>("member");
  const [choice, setChoice] = useState("");

  if (me.isError) return <ErrorState error={me.error} retry={() => void me.refetch()} />;
  if (detail.isError) {
    if (detail.error instanceof ApiError && detail.error.status === 404) {
      return (
        <Empty title={t("No such organization")}>
          <p>{t("This account is not a member of an organization with that id.")}</p>
          <p className="mt-3"><Link className="link" to={`/p/${project}/organizations`}>{t("All organizations")}</Link></p>
        </Empty>
      );
    }
    return <ErrorState error={detail.error} retry={() => void detail.refetch()} />;
  }
  if (!me.data || !detail.data) return <Loading rows={4} />;

  const org = detail.data;
  const manage = canManageOrg(org.role);
  const selfId = me.data.user.id;
  const emailValid = /^[^@\s]+@[^@\s]+\.[^@\s]+$/.test(email.trim());
  const available = ungroupedProjects(me.data.projects, org.projects);
  const assignId = choice !== "" && available.some((p) => p.id === choice) ? choice : (available[0]?.id ?? "");

  const onAddMember = (e: FormEvent) => {
    e.preventDefault();
    if (!emailValid || addMember.isPending) return;
    addMember.mutate(
      { email: email.trim().toLowerCase(), role },
      {
        onSuccess: (m) => {
          setEmail("");
          toast.success(t("Member added"), { description: t("{email} is now {role} in {org}.", { email: m.email, role: tText(m.role), org: org.name }) });
        },
        onError: fail(t("Could not add the member")),
      },
    );
  };
  const onAssign = (e: FormEvent) => {
    e.preventDefault();
    if (assignId === "" || assign.isPending) return;
    assign.mutate(assignId, {
      onSuccess: () => {
        setChoice("");
        toast.success(t("Project grouped"), { description: t("The project now sits in this organization.") });
      },
      onError: fail(t("Could not group the project")),
    });
  };

  return (
    <>
      <PageHead title={org.name} eyebrow={<Crumb to={`/p/${project}/organizations`} label={t("Organizations")} id={org.id} />} sub={t("Grouped projects and members for {org}. Organization membership grants no project access - project members decide that.", { org: org.name })} />
      <Plaque
        label={t("Organization")}
        testId="org-info"
        facts={[
          { k: t("Name"), v: org.name },
          { k: t("Your role"), v: <span className="capitalize">{tText(org.role)}</span> },
          { k: t("Created"), v: created(org.created_at) },
          { k: t("Monthly message limit"), v: org.monthly_message_limit ? formatNumber(org.monthly_message_limit) : t("Unlimited") },
        ]}
      />
      {manage && (
        <form
          className="askbar mt-3"
          data-testid="org-quota-form"
          onSubmit={(e) => {
            e.preventDefault();
            const n = Number(quotaText ?? org.monthly_message_limit ?? 0);
            if (!Number.isInteger(n) || n < 0) return;
            updateQuota.mutate(n, {
              onSuccess: () => toast.success(t("Monthly message limit updated"), { description: org.name }),
              onError: fail(t("Could not update the monthly message limit")),
            });
          }}
        >
          <div className="field">
            <Label htmlFor="org-quota-limit">{t("Monthly message limit (0 = unlimited)")}</Label>
            <Input id="org-quota-limit" inputMode="numeric" value={quotaText ?? String(org.monthly_message_limit ?? 0)} onChange={(e) => setQuotaText(e.target.value)} data-testid="org-quota-limit" />
          </div>
          <Button type="submit" disabled={updateQuota.isPending} data-testid="org-quota-submit">
            {updateQuota.isPending ? t("Saving") : t("Save limit")}
          </Button>
        </form>
      )}

      <section className="section" aria-label={t("Projects")}>
        <div className="section-head"><h2>{t("Projects")}</h2></div>
        <div className="grid gap-3" data-testid="org-projects">
          {org.projects.length === 0 ? (
            <Empty title={t("No projects grouped yet")}>
              <p>{t("Group one of your projects below and it will be listed here. Grouping changes nothing about who can open it.")}</p>
            </Empty>
          ) : (
            org.projects.map((p) => <OrgProjectRow key={p.id} orgId={org.id} project={p} manage={manage} />)
          )}
        </div>
        {manage ? (
          available.length === 0 ? (
            <p className="subtle mt-3 text-sm" data-testid="org-projects-none-left">{t("Every project you can see is already grouped here.")}</p>
          ) : (
            <form onSubmit={onAssign} className="askbar mt-3" data-testid="assign-project-form">
              <div className="field">
                <Label htmlFor="assign-project">{t("Group a project")}</Label>
                <Select id="assign-project" className={roleSelectClass} data-testid="assign-project" value={assignId} onChange={(e) => setChoice(e.target.value)}>
                  {available.map((p) => (
                    <option key={p.id} value={p.id}>{p.name} ({p.slug})</option>
                  ))}
                </Select>
              </div>
              <Button type="submit" disabled={assign.isPending} data-testid="assign-project-submit">
                <Plus size={16} /> {assign.isPending ? t("Grouping…") : t("Group project")}
              </Button>
            </form>
          )
        ) : (
          <p className="sub" data-testid="org-projects-admin-only">{t("Only organization owners and admins can group or ungroup projects.")}</p>
        )}
      </section>

      <section className="section" aria-label={t("Members")}>
        <div className="section-head"><h2>{t("Members")}</h2></div>
        {org.members.length === 0 ? (
          <Empty title={t("No members yet")}><p>{t("A member of this organization would be listed here.")}</p></Empty>
        ) : (
          <table className="table table-stack" aria-label={t("Organization members")} data-testid="org-members-table">
            <thead>
              <tr><th scope="col">{t("Member")}</th><th scope="col">{t("Role")}</th><th scope="col">{t("Joined")}</th><th scope="col"><span className="sr-only">{t("Actions")}</span></th></tr>
            </thead>
            <tbody>
              {org.members.map((m) => (
                <OrgMemberRow key={m.user_id} orgId={org.id} member={m} callerRole={org.role} selfId={selfId} />
              ))}
            </tbody>
          </table>
        )}
        {manage ? (
          <form onSubmit={onAddMember} className="askbar mt-3" data-testid="add-org-member-form">
            <div className="field">
              <Label htmlFor="org-member-email">{t("Add by email")}</Label>
              <Input id="org-member-email" data-testid="org-member-email" type="email" autoComplete="off" placeholder="name@example.com" value={email} onChange={(e) => setEmail(e.target.value)} />
            </div>
            <div className="field">
              <Label htmlFor="org-member-role">{t("Role")}</Label>
              <Select
                id="org-member-role"
                className={roleSelectClass}
                data-testid="org-member-role"
                value={role}
                // SAFETY: the select only renders options whose values are OrgRoles.
                onChange={(e) => setRole(e.target.value as OrgRole)}
              >
                {ORG_ROLES.map((r) => (
                  <option key={r.value} value={r.value} disabled={r.value === "owner" && org.role !== "owner"}>
                    {tText(r.label)}
                  </option>
                ))}
              </Select>
            </div>
            <div className="actions">
              <Button type="submit" data-testid="add-org-member" disabled={!emailValid || addMember.isPending}>
                {addMember.isPending ? t("Adding…") : t("Add member")}
              </Button>
            </div>
            <p className="field-help">{t("The person needs a herald account with that email. Adding an existing member re-roles them.")}</p>
          </form>
        ) : (
          <p className="sub" data-testid="org-members-admin-only">{t("Only organization owners and admins can add or remove members.")}</p>
        )}
      </section>
    </>
  );
}

export default function Organizations() {
  useLocale();
  const project = useProject();
  const { id } = useParams();
  if (id) return <OrgDetail id={id} />;
  return (
    <>
      <PageHead
        title={t("Organizations")}
        sub={t("Group workspaces for agencies or teams. Membership here does not grant access to individual projects.")}
        actions={<CurlButton path="/v1/organizations" />}
      />
      <OrgList project={project} />
    </>
  );
}
