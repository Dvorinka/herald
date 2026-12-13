import { useState, type FormEvent } from "react";
import { Link, useSearchParams } from "react-router";
import { toast } from "sonner";

import { KeyRound, Trash2 } from "lucide-react";

import { ApiError, type Schemas } from "@/api/client";
import { useAuditEvents, useCreateInvite, useInvites, useMe, useMembers, useProjectRateLimits, useProjectRecord, useProviders, useRemoveMember, useRetentionSettings, useRevokeInvite, useSetProjectDefaultProvider, useSetProjectRateLimits, useTrackingSettings, useUpdateMemberRole, useUpdateRetentionSettings, useUpdateTrackingSettings, useVerifyTrackingDomain } from "@/api/queries";
import { CurlButton, Empty, ErrorState, Loading, PageHead, Seg, Tabs } from "@/components/common";
import { actorLabel } from "@/components/timeline";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { formatRelative } from "@/lib/format";
import { useProject } from "@/lib/project";
import { routeForId } from "@/shell/nav";

type Tab = "project" | "members" | "retention" | "tracking" | "rate-limits" | "audit";
type Retention = Schemas["RetentionSettings"];
type Member = Schemas["Member"];
type Role = Member["role"];

const ROLES: { value: Role; label: string }[] = [
  { value: "owner", label: "Owner" },
  { value: "admin", label: "Admin" },
  { value: "developer", label: "Developer" },
  { value: "viewer", label: "Viewer" },
];

const roleSelectClass = "h-10 w-full min-w-0 rounded-md border border-border-strong bg-bg px-3 text-md text-fg";

/** Whether the caller may change this member's role or remove them: admins and owners manage members, owners alone manage owners, and nobody manages themselves. */
export function canManageMember(callerRole: string, selfId: string, member: Member): boolean {
  if (member.id === selfId) return false;
  if (callerRole !== "admin" && callerRole !== "owner") return false;
  return member.role !== "owner" || callerRole === "owner";
}

type RateLimits = Schemas["ProjectRateLimits"];

const days = (s: string): number | null => {
  if (!/^\d+$/.test(s.trim())) return null;
  const n = Number(s);
  return n <= 36_500 ? n : null;
};

/** Only the fields that changed, or null when nothing valid changed. */
export function retentionBody(cur: Retention, inbound: string, outbound: string): Schemas["RetentionSettingsUpdate"] | null {
  const inD = days(inbound);
  const outD = days(outbound);
  if (inD === null || outD === null) return null;
  const body: Schemas["RetentionSettingsUpdate"] = {};
  if (inD !== cur.inbound_days) body.inbound_days = inD;
  if (outD !== cur.outbound_days) body.outbound_days = outD;
  return body.inbound_days === undefined && body.outbound_days === undefined ? null : body;
}

export function retentionInvalid(inbound: string, outbound: string): boolean {
  return days(inbound) === null || days(outbound) === null;
}

/** One override field: empty is null (the instance default), digits are the value, anything else is invalid (undefined). */
const rateValue = (s: string): number | null | undefined => {
  const v = s.trim();
  if (v === "") return null;
  if (!/^\d+$/.test(v)) return undefined;
  const n = Number(v);
  return Number.isSafeInteger(n) ? n : undefined;
};

/** The full-replace PUT body (both fields, explicit nulls), or null when a field is invalid. */
export function rateLimitBody(key: string, project: string): Schemas["ProjectRateLimitsUpdate"] | null {
  const k = rateValue(key);
  const p = rateValue(project);
  if (k === undefined || p === undefined) return null;
  return { key_per_minute: k, project_per_minute: p };
}

export function rateLimitInvalid(key: string, project: string): boolean {
  return rateValue(key) === undefined || rateValue(project) === undefined;
}

export function rateLimitsChanged(cur: RateLimits, body: Schemas["ProjectRateLimitsUpdate"]): boolean {
  return body.key_per_minute !== cur.key_per_minute || body.project_per_minute !== cur.project_per_minute;
}

function ProjectTab() {
  const project = useProject();
  const me = useMe();
  if (me.isError) return <ErrorState error={me.error} retry={() => void me.refetch()} />;
  if (!me.data) return <Loading rows={3} />;
  const p = me.data.projects.find((x) => x.slug === project);
  if (!p) {
    return (
      <Empty title="No project by that name">
        <p>This account cannot see a project called {project}.</p>
      </Empty>
    );
  }
  return (
    <>
      <dl className="kv" data-testid="project-info">
        <div><dt>Name</dt><dd>{p.name}</dd></div>
        <div><dt>Slug</dt><dd className="mono">{p.slug}</dd></div>
        <div><dt>Project ID</dt><dd className="mono">{p.id}</dd></div>
        <div><dt>Your role</dt><dd>{p.role}</dd></div>
        <div><dt>Domains</dt><dd>{p.domains}</dd></div>
      </dl>
      <DefaultProvider slug={project} />
    </>
  );
}

function DefaultProvider({ slug }: { slug: string }) {
  const record = useProjectRecord(slug);
  if (record.isError) {
    // GET /v1/projects/{slug} is admin-only; other roles still see the info above.
    if (record.error instanceof ApiError && record.error.status === 403) {
      return (
        <p className="sub" data-testid="default-provider-admin-only">
          Only project admins can see or change the default provider.
        </p>
      );
    }
    return <ErrorState error={record.error} retry={() => void record.refetch()} />;
  }
  if (!record.data) return <Loading rows={2} />;
  // Key remounts the form when the saved value changes, so drafts start from it.
  return <DefaultProviderForm key={record.data.default_provider_id ?? ""} slug={slug} cur={record.data.default_provider_id ?? null} />;
}

function DefaultProviderForm({ slug, cur }: { slug: string; cur: string | null }) {
  const providers = useProviders();
  const save = useSetProjectDefaultProvider(slug);
  const rows = providers.data?.data ?? [];
  const [choice, setChoice] = useState(cur ?? "");
  const body = defaultProviderBody(cur, choice);
  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!body || !("default_provider_id" in body) || save.isPending) return;
    save.mutate(body.default_provider_id ?? null, {
      onSuccess: () => toast.success("Default provider updated"),
      onError: (err) => toast.error("Not saved", { description: err instanceof ApiError ? err.message : "The request failed." }),
    });
  };

  if (providers.isError) return <ErrorState error={providers.error} retry={() => void providers.refetch()} />;
  if (!providers.data) return <Loading rows={2} />;
  return (
    <form onSubmit={onSubmit} data-testid="default-provider-form">
      <div className="field">
        <Label htmlFor="default-provider">Default provider</Label>
        <select
          id="default-provider"
          className="h-10 w-full min-w-0 rounded-md border border-border-strong bg-bg px-3 text-md text-fg"
          value={choice}
          onChange={(e) => setChoice(e.target.value)}
          data-testid="default-provider"
        >
          <option value="">Instance provider</option>
          {cur !== null && !rows.some((p) => p.id === cur) && (
            <option value={cur}>{cur}</option>
          )}
          {rows.map((p) => (
            <option key={p.id} value={p.id}>{p.name} ({p.type.toUpperCase()})</option>
          ))}
        </select>
        <span className="field-help">Used when a sending domain selects no provider of its own: request → domain → project → instance.</span>
      </div>
      <div className="actions">
        <Button type="submit" data-testid="default-provider-save" disabled={body === null || save.isPending}>
          {save.isPending ? "Saving…" : "Save default provider"}
        </Button>
      </div>
    </form>
  );
}

/** The PATCH body for a changed default provider (`""` in the select means the instance provider), or null when unchanged. */
export function defaultProviderBody(cur: string | null | undefined, choice: string): Schemas["UpdateProjectRequest"] | null {
  const next = choice === "" ? null : choice;
  return next === (cur ?? null) ? null : { default_provider_id: next };
}

function RetentionTab() {
  const q = useRetentionSettings();
  if (q.isError) return <ErrorState error={q.error} retry={() => void q.refetch()} />;
  if (!q.data) return <Loading rows={3} />;
  // key remounts the form when the saved values change, so drafts start from them.
  return <RetentionForm key={`${q.data.inbound_days}/${q.data.outbound_days}`} cur={q.data} />;
}

function RetentionForm({ cur }: { cur: Retention }) {
  const save = useUpdateRetentionSettings();
  const [inbound, setInbound] = useState(String(cur.inbound_days));
  const [outbound, setOutbound] = useState(String(cur.outbound_days));

  const body = retentionBody(cur, inbound, outbound);
  const invalid = retentionInvalid(inbound, outbound);
  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!body || save.isPending) return;
    save.mutate(body, {
      onSuccess: () => toast.success("Retention updated"),
      onError: (err) => toast.error("Not saved", { description: err instanceof ApiError ? err.message : "The request failed." }),
    });
  };

  return (
    <form onSubmit={onSubmit} data-testid="retention-form">
      <p className="sub">
        A nightly sweeper removes message bodies older than these windows and keeps metadata and events.
        Raw inbound past its window answers <span className="mono">410 raw_expired</span>. <span className="mono">0</span> expires bodies on the next sweep.
      </p>
      <div className="field">
        <Label htmlFor="retention-inbound">Raw inbound days</Label>
        <Input id="retention-inbound" data-testid="retention-inbound" type="number" min={0} max={36500} step={1} inputMode="numeric" value={inbound} onChange={(e) => setInbound(e.target.value)} />
      </div>
      <div className="field">
        <Label htmlFor="retention-outbound">Outbound body days</Label>
        <Input id="retention-outbound" data-testid="retention-outbound" type="number" min={0} max={36500} step={1} inputMode="numeric" value={outbound} onChange={(e) => setOutbound(e.target.value)} />
      </div>
      {invalid && (
        <p className="notice t-gules" role="alert">
          <span className="text">Each window is a whole number of days from 0 to 36500.</span>
        </p>
      )}
      <div className="actions">
        <Button type="submit" data-testid="retention-save" disabled={body === null || save.isPending}>
          {save.isPending ? "Saving…" : "Save retention"}
        </Button>
        {body !== null && <CurlButton method="PATCH" path="/v1/settings/retention" body={body} />}
      </div>
    </form>
  );
}

function RateLimitsTab() {
  const slug = useProject();
  const q = useProjectRateLimits(slug);
  if (q.isError) {
    // GET /v1/projects/{slug}/rate-limits is admin-only; other roles see why there is no form.
    if (q.error instanceof ApiError && q.error.status === 403) {
      return (
        <p className="sub" data-testid="rate-limits-admin-only">
          Only project admins can see or change the rate limits.
        </p>
      );
    }
    return <ErrorState error={q.error} retry={() => void q.refetch()} />;
  }
  if (!q.data) return <Loading rows={3} />;
  // key remounts the form when the saved values change, so drafts start from them.
  return <RateLimitsForm key={`${q.data.key_per_minute ?? ""}/${q.data.project_per_minute ?? ""}`} slug={slug} cur={q.data} />;
}

function RateLimitsForm({ slug, cur }: { slug: string; cur: RateLimits }) {
  const save = useSetProjectRateLimits(slug);
  const [key, setKey] = useState(cur.key_per_minute === null ? "" : String(cur.key_per_minute));
  const [project, setProject] = useState(cur.project_per_minute === null ? "" : String(cur.project_per_minute));

  const body = rateLimitBody(key, project);
  const invalid = rateLimitInvalid(key, project);
  const changed = body !== null && rateLimitsChanged(cur, body);
  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!body || !changed || save.isPending) return;
    save.mutate(body, {
      onSuccess: () => toast.success("Rate limits updated"),
      onError: (err) => toast.error("Not saved", { description: err instanceof ApiError ? err.message : "The request failed." }),
    });
  };

  return (
    <form onSubmit={onSubmit} data-testid="rate-limits-form">
      <p className="sub">
        Requests per minute, over the instance defaults. Leave a field empty to use the instance default, enter <span className="mono">0</span> to
        disable that bucket for this project. Takes effect on the next request; tokens already spent stay spent.
      </p>
      <div className="field">
        <Label htmlFor="rate-limit-key">Per API key</Label>
        <Input id="rate-limit-key" data-testid="rate-limit-key" type="number" min={0} step={1} inputMode="numeric" placeholder="Instance default" value={key} onChange={(e) => setKey(e.target.value)} />
      </div>
      <div className="field">
        <Label htmlFor="rate-limit-project">Per project</Label>
        <Input id="rate-limit-project" data-testid="rate-limit-project" type="number" min={0} step={1} inputMode="numeric" placeholder="Instance default" value={project} onChange={(e) => setProject(e.target.value)} />
      </div>
      {invalid && (
        <p className="notice t-gules" role="alert">
          <span className="text">Each override is empty (instance default) or a whole number of requests per minute from 0 up.</span>
        </p>
      )}
      <div className="actions">
        <Button type="submit" data-testid="rate-limits-save" disabled={!changed || save.isPending}>
          {save.isPending ? "Saving…" : "Save rate limits"}
        </Button>
      </div>
    </form>
  );
}

type Tracking = Schemas["TrackingSettings"];

const trackingHostRe = /^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$/;

/** A blank domain clears the custom domain; anything else must be a hostname. */
export function trackingDomainValid(domain: string): boolean {
  const d = domain.trim().toLowerCase().replace(/\.$/, "");
  return d === "" || trackingHostRe.test(d);
}

/** Only the fields that changed, or null when nothing changed. A blank domain field clears the stored one. */
export function trackingBody(cur: Tracking, enabled: boolean, domain: string): Schemas["TrackingSettingsUpdate"] | null {
  const body: Schemas["TrackingSettingsUpdate"] = {};
  if (enabled !== cur.tracking_enabled) body.tracking_enabled = enabled;
  const cleaned = domain.trim().toLowerCase().replace(/\.$/, "");
  const next = cleaned === "" ? null : cleaned;
  if (next !== (cur.tracking_domain ?? null)) body.tracking_domain = next;
  return body.tracking_enabled === undefined && body.tracking_domain === undefined ? null : body;
}

function TrackingTab() {
  const q = useTrackingSettings();
  if (q.isError) {
    if (q.error instanceof ApiError && q.error.status === 403) {
      return (
        <p className="sub" data-testid="tracking-admin-only">
          Only project admins can see or change tracking settings.
        </p>
      );
    }
    return <ErrorState error={q.error} retry={() => void q.refetch()} />;
  }
  if (!q.data) return <Loading rows={3} />;
  return <TrackingForm key={`${q.data.tracking_enabled}/${q.data.tracking_domain ?? ""}/${q.data.tracking_domain_status}`} cur={q.data} />;
}

function TrackingForm({ cur }: { cur: Tracking }) {
  const save = useUpdateTrackingSettings();
  const verify = useVerifyTrackingDomain();
  const [enabled, setEnabled] = useState(cur.tracking_enabled);
  const [domain, setDomain] = useState(cur.tracking_domain ?? "");

  const body = trackingBody(cur, enabled, domain);
  const invalid = !trackingDomainValid(domain);
  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!body || invalid || save.isPending) return;
    save.mutate(body, {
      onSuccess: () => toast.success("Tracking settings updated"),
      onError: (err) => toast.error("Not saved", { description: err instanceof ApiError ? err.message : "The request failed." }),
    });
  };
  const onVerify = () => {
    if (verify.isPending) return;
    verify.mutate(undefined, {
      onSuccess: (d) => toast.success(d.tracking_domain_status === "verified" ? "Tracking domain verified" : "CNAME not pointing at herald yet", { description: d.tracking_domain_status === "verified" ? undefined : "Check the record below and try again." }),
      onError: (err) => toast.error("Not checked", { description: err instanceof ApiError ? err.message : "The request failed." }),
    });
  };

  return (
    <form onSubmit={onSubmit} data-testid="tracking-form">
      <p className="sub">
        Open and click tracking is off until enabled. When on, sends carry a 1px open pixel and rewritten click
        links. A verified custom domain replaces the instance host in those links; until it verifies, links keep
        using the instance host.
      </p>
      <div className="field">
        <label className="field-label" htmlFor="tracking-enabled">
          <input id="tracking-enabled" type="checkbox" className="mr-2 size-4 accent-current align-[-2px]" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} data-testid="tracking-enabled" />
          Track opens and clicks
        </label>
        <span className="field-help">Per project. A message opts out with the X-Herald-No-Track header.</span>
      </div>
      <div className="field">
        <Label htmlFor="tracking-domain">Custom tracking domain</Label>
        <Input id="tracking-domain" data-testid="tracking-domain" type="text" autoComplete="off" placeholder="track.example.com" value={domain} onChange={(e) => setDomain(e.target.value)} />
        <span className="field-help">
          Status: <span data-testid="tracking-domain-status">{cur.tracking_domain_status}</span>
          {cur.tracking_domain_checked_at ? <> · checked <time title={cur.tracking_domain_checked_at}>{formatRelative(cur.tracking_domain_checked_at)}</time></> : null}
          {". "}Leave empty to use the instance host.
        </span>
      </div>
      {invalid && (
        <p className="notice t-gules" role="alert">
          <span className="text">The tracking domain must be a hostname such as track.example.com.</span>
        </p>
      )}
      {cur.tracking_target_host && domain.trim() !== "" && (
        <div className="field" data-testid="tracking-cname-help">
          <p className="sub">
            Point a CNAME at herald, then verify: <span className="mono">{domain.trim().toLowerCase().replace(/\.$/, "")} CNAME {cur.tracking_target_host}</span>.
            Terminate TLS for the custom host at your proxy and forward it to herald; the same tracking endpoints answer there.
          </p>
        </div>
      )}
      {!cur.tracking_target_host && (
        <p className="sub" data-testid="tracking-no-public-url">
          The instance has no public URL configured, so there is no tracking host for a CNAME to point at yet.
        </p>
      )}
      <div className="actions">
        <Button type="submit" data-testid="tracking-save" disabled={body === null || invalid || save.isPending}>
          {save.isPending ? "Saving…" : "Save tracking"}
        </Button>
        <Button type="button" variant="secondary" data-testid="tracking-verify" disabled={verify.isPending || (cur.tracking_domain ?? "") === ""} onClick={onVerify}>
          {verify.isPending ? "Checking…" : "Verify CNAME"}
        </Button>
        {body !== null && <CurlButton method="PATCH" path="/v1/settings/tracking" body={body} />}
      </div>
    </form>
  );
}

/** An invite token is shown exactly once, at creation. */
function TokenNotice({ token }: { token: string }) {
  return (
    <div className="notice" role="alert" data-testid="invite-token-notice">
      <div className="title"><KeyRound size={16} /> Invite token — copy it now, it will not be shown again</div>
      <pre className="code mt-2">{token}</pre>
      <p className="subtle mt-2">
        Send it to the invitee. They accept at <span className="mono">POST /v1/invites/accept</span> with this token alone
        if they have no account yet, or signed in as the invited email. Herald stores only its hash; the invite expires in 7 days.
      </p>
    </div>
  );
}

function MemberRow({ member, callerRole, selfId }: { member: Member; callerRole: string; selfId: string }) {
  const change = useUpdateMemberRole();
  const remove = useRemoveMember();
  const [confirm, setConfirm] = useState(false);
  const manage = canManageMember(callerRole, selfId, member);
  const isSelf = member.id === selfId;

  // SAFETY: the select only renders options whose values are Roles.
  const onSelectRole = (value: string) => onRole(value as Role);
  const onRole = (role: Role) =>
    change.mutate(
      { id: member.id, role },
      {
        onSuccess: () => toast.success("Role updated", { description: `${member.email} is now ${role}.` }),
        onError: (err) => toast.error("Not updated", { description: err instanceof ApiError ? err.message : "The request failed." }),
      },
    );
  const onRemove = () =>
    remove.mutate(member.id, {
      onSuccess: () => toast.success("Member removed", { description: `${member.email} no longer has access to this project.` }),
      onError: (err) => toast.error("Not removed", { description: err instanceof ApiError ? err.message : "The request failed." }),
    });

  return (
    <tr className="member-row">
      <td data-label="Member">
        <div>
          {member.name}
          {isSelf && <> {" "}<span className="tag">You</span></>}
        </div>
        <div className="subtle mono truncate">{member.email}</div>
      </td>
      <td data-label="Role">
        <select
          className={roleSelectClass}
          aria-label={`Role for ${member.email}`}
          data-testid={`member-role-${member.id}`}
          value={member.role}
          disabled={!manage || change.isPending}
          onChange={(e) => onSelectRole(e.target.value)}
        >
          {ROLES.map((r) => (
            <option key={r.value} value={r.value} disabled={r.value === "owner" && callerRole !== "owner"}>
              {r.label}
            </option>
          ))}
        </select>
      </td>
      <td data-label="Joined" data-sm="hide" className="whitespace-nowrap">
        <time title={member.created_at}>{formatRelative(member.created_at)}</time>
      </td>
      <td data-label="">
        {manage &&
          (confirm ? (
            <Button variant="danger" onClick={onRemove} disabled={remove.isPending} data-testid={`confirm-remove-member-${member.id}`}>
              <Trash2 />
              {remove.isPending ? "Removing" : "Confirm remove"}
            </Button>
          ) : (
            <Button variant="secondary" onClick={() => setConfirm(true)} data-testid={`remove-member-${member.id}`}>
              <Trash2 />
              Remove
            </Button>
          ))}
      </td>
    </tr>
  );
}

function InviteRow({ invite }: { invite: Schemas["Invite"] }) {
  const revoke = useRevokeInvite();
  const [confirm, setConfirm] = useState(false);
  const onRevoke = () =>
    revoke.mutate(invite.id, {
      onSuccess: () => toast.success("Invite revoked"),
      onError: (err) => toast.error("Not revoked", { description: err instanceof ApiError ? err.message : "The request failed." }),
    });
  return (
    <tr className="invite-row">
      <td data-label="Email" className="mono truncate">{invite.email}</td>
      <td data-label="Role">{invite.role}</td>
      <td data-label="Expires" data-sm="hide" className="whitespace-nowrap">
        <time title={invite.expires_at}>{formatRelative(invite.expires_at)}</time>
      </td>
      <td data-label="">
        {confirm ? (
          <Button variant="danger" onClick={onRevoke} disabled={revoke.isPending} data-testid={`confirm-revoke-invite-${invite.id}`}>
            {revoke.isPending ? "Revoking" : "Confirm revoke"}
          </Button>
        ) : (
          <Button variant="secondary" onClick={() => setConfirm(true)} data-testid={`revoke-invite-${invite.id}`}>
            Revoke
          </Button>
        )}
      </td>
    </tr>
  );
}

function MembersTab() {
  const project = useProject();
  const me = useMe();
  const members = useMembers();
  const invites = useInvites();
  const create = useCreateInvite();
  const [token, setToken] = useState<string | null>(null);
  const [email, setEmail] = useState("");
  const [role, setRole] = useState<Role>("developer");

  if (me.isError) return <ErrorState error={me.error} retry={() => void me.refetch()} />;
  if (members.isError) return <ErrorState error={members.error} retry={() => void members.refetch()} />;
  if (!me.data || !members.data) return <Loading rows={4} />;

  const selfId = me.data.user.id;
  const callerRole = me.data.projects.find((x) => x.slug === project)?.role ?? "";
  const admin = callerRole === "admin" || callerRole === "owner";
  const invitesForbidden = invites.error instanceof ApiError && invites.error.status === 403;
  const rows = members.data.data;
  const pending = invites.data?.data ?? [];
  const emailValid = /^[^@\s]+@[^@\s]+\.[^@\s]+$/.test(email.trim());

  // SAFETY: the select only renders options whose values are Roles.
  const onSelectInviteRole = (value: string) => setRole(value as Role);
  const onInvite = (e: FormEvent) => {
    e.preventDefault();
    if (!emailValid || create.isPending) return;
    create.mutate(
      { email: email.trim().toLowerCase(), role },
      {
        onSuccess: (d) => {
          setToken(d.token ?? null);
          setEmail("");
          toast.success("Invite created", { description: "Copy the token now; it is shown only once." });
        },
        onError: (err) => toast.error("Not invited", { description: err instanceof ApiError ? err.message : "The request failed." }),
      },
    );
  };

  return (
    <div>
      <p className="sub">
        Everyone signed in to this project. Owners manage other owners; admins manage everyone else.
        Nobody can change their own role or remove themselves.
      </p>
      {rows.length === 0 ? (
        <Empty title="No members yet">
          <p>A member of this project would be listed here.</p>
        </Empty>
      ) : (
        <table className="table table-stack" aria-label="Project members" data-testid="members-table">
          <thead>
            <tr><th scope="col">Member</th><th scope="col">Role</th><th scope="col">Joined</th><th scope="col"><span className="sr-only">Actions</span></th></tr>
          </thead>
          <tbody>
            {rows.map((m) => (
              <MemberRow key={m.id} member={m} callerRole={callerRole} selfId={selfId} />
            ))}
          </tbody>
        </table>
      )}

      {admin && !invitesForbidden ? (
        <form onSubmit={onInvite} data-testid="invite-form">
          <div className="field">
            <Label htmlFor="invite-email">Invite by email</Label>
            <Input id="invite-email" data-testid="invite-email" type="email" autoComplete="off" placeholder="name@example.com" value={email} onChange={(e) => setEmail(e.target.value)} />
          </div>
          <div className="field">
            <Label htmlFor="invite-role">Role</Label>
            <select id="invite-role" className={roleSelectClass} data-testid="invite-role" value={role} onChange={(e) => onSelectInviteRole(e.target.value)}>
              {ROLES.map((r) => (
                <option key={r.value} value={r.value} disabled={r.value === "owner" && callerRole !== "owner"}>
                  {r.label}
                </option>
              ))}
            </select>
          </div>
          <div className="actions">
            <Button type="submit" data-testid="invite-send" disabled={!emailValid || create.isPending}>
              {create.isPending ? "Inviting…" : "Invite"}
            </Button>
          </div>
        </form>
      ) : (
        <p className="sub" data-testid="invites-admin-only">
          Only project admins and owners can invite people and see pending invites.
        </p>
      )}
      {token && <TokenNotice token={token} />}

      {!invitesForbidden &&
        (invites.isError ? (
          <ErrorState error={invites.error} retry={() => void invites.refetch()} />
        ) : !invites.data ? (
          <Loading rows={2} />
        ) : pending.length === 0 ? (
          <p className="subtle" data-testid="invites-empty">No pending invites.</p>
        ) : (
          <table className="table table-stack" aria-label="Pending invites" data-testid="invites-table">
            <thead>
              <tr><th scope="col">Email</th><th scope="col">Role</th><th scope="col">Expires</th><th scope="col"><span className="sr-only">Actions</span></th></tr>
            </thead>
            <tbody>
              {pending.map((inv) => (
                <InviteRow key={inv.id} invite={inv} />
              ))}
            </tbody>
          </table>
        ))}
    </div>
  );
}

const AUDIT_FILTERS: { value: string; label: string }[] = [
  { value: "", label: "All actions" },
  { value: "apikey.*", label: "API keys" },
  { value: "member.*", label: "Members" },
  { value: "project.*", label: "Project" },
  { value: "domain.*", label: "Domains" },
  { value: "webhook_endpoint.*", label: "Webhooks" },
  { value: "inbound_source.*", label: "Inbound sources" },
  { value: "provider.*", label: "Providers" },
  { value: "settings.*", label: "Settings" },
];

const AUDIT_ACTORS: { value: string; label: string }[] = [
  { value: "", label: "All actors" },
  { value: "user", label: "User" },
  { value: "api_key", label: "API key" },
];

/** One readable line for the recorded change: the target name, email or URL the audit row carries. */
function auditDetail(e: Schemas["AuditLogEntry"]): string {
  const d = e.data ?? {};
  for (const k of ["name", "email", "url"] as const) {
    const v = d[k];
    if (typeof v === "string" && v !== "") return v;
  }
  return e.detail ?? "";
}

function AuditTab() {
  const project = useProject();
  const [type, setType] = useState("");
  const [actorType, setActorType] = useState("");
  const q = useAuditEvents(type, actorType);
  const events = q.data?.pages.flatMap((pg) => pg.data) ?? [];
  const curl = `/v1/audit-log?limit=50${type ? `&type=${encodeURIComponent(type)}` : ""}${actorType ? `&actor_type=${encodeURIComponent(actorType)}` : ""}`;

  return (
    <div>
      <div className="actions">
        <Seg value={type} options={AUDIT_FILTERS} onChange={setType} label="Filter audit log by action" />
        <Seg value={actorType} options={AUDIT_ACTORS} onChange={setActorType} label="Filter audit log by actor" />
        <CurlButton path={curl} />
      </div>
      {q.isError ? (
        q.error instanceof ApiError && q.error.status === 403 ? (
          <p className="sub" data-testid="audit-admin-only">
            The audit log is available to project admins and owners; your role can open it from the API only with an admin credential.
          </p>
        ) : (
          <ErrorState error={q.error} retry={() => void q.refetch()} />
        )
      ) : !q.data ? (
        <Loading rows={4} />
      ) : events.length === 0 ? (
        <Empty title="No admin actions yet">
          <p>No admin action has been recorded in this project{type || actorType ? " matching those filters" : ""}. Keys, members, domains, providers, webhooks and settings changes appear here.</p>
        </Empty>
      ) : (
        <>
          <table className="table table-stack audit-log" aria-label="Audit log" data-testid="audit-table">
            <thead>
              <tr><th scope="col">When</th><th scope="col">Action</th><th scope="col">Target</th><th scope="col">Detail</th><th scope="col">Actor</th><th scope="col">IP</th></tr>
            </thead>
            <tbody>
              {events.map((e) => {
                const route = routeForId(e.subject_id);
                return (
                  <tr key={e.id}>
                    <td data-label="When" className="whitespace-nowrap"><time title={e.created_at}>{formatRelative(e.created_at)}</time></td>
                    <td data-label="Action" className="mono break-all">{e.type}</td>
                    <td data-label="Target" className="mono break-all">
                      {route ? <Link className="link" to={`/p/${project}/${route}`}>{e.subject_id}</Link> : e.subject_id}
                    </td>
                    <td data-label="Detail">{auditDetail(e)}</td>
                    <td data-label="Actor">{actorLabel(e) ?? "—"}</td>
                    <td data-label="IP" className="mono">{e.actor_ip ?? "—"}</td>
                  </tr>
                );
              })}
            </tbody>
          </table>
          {q.hasNextPage && (
            <div className="actions">
              <Button variant="secondary" data-testid="audit-more" disabled={q.isFetchingNextPage} onClick={() => void q.fetchNextPage()}>
                {q.isFetchingNextPage ? "Loading…" : "Load more audit rows"}
              </Button>
            </div>
          )}
        </>
      )}
    </div>
  );
}

export default function Settings() {
  const [searchParams, setSearchParams] = useSearchParams();
  const raw = searchParams.get("tab");
  const tab: Tab = raw === "members" || raw === "retention" || raw === "tracking" || raw === "rate-limits" || raw === "audit" ? raw : "project";
  return (
    <div>
      <PageHead
        title="Settings"
        sub={tab === "retention"
          ? "How long herald keeps message bodies for this project."
          : tab === "tracking"
            ? "Open/click tracking and its custom domain for this project."
            : tab === "rate-limits"
              ? "Per-project overrides over the instance rate-limit sizes."
              : tab === "audit"
                ? "Every admin action in this project, by whom and from where."
                : "This project, as the API sees it."}
        actions={tab === "retention" ? <CurlButton path="/v1/settings/retention" /> : undefined}
      />
      <Tabs
        label="Settings sections"
        idPrefix="settings-sections"
        value={tab}
        onChange={(t) => setSearchParams(t === "project" ? {} : { tab: t })}
        tabs={[
          { value: "project", label: "Project" },
          { value: "members", label: "Members" },
          { value: "retention", label: "Retention" },
          { value: "tracking", label: "Tracking" },
          { value: "rate-limits", label: "Rate limits" },
          { value: "audit", label: "Audit log" },
        ]}
      />
      <div role="tabpanel" id={`settings-sections-panel-${tab}`} aria-labelledby={`settings-sections-${tab}`}>
        {tab === "project" && <ProjectTab />}
        {tab === "members" && <MembersTab />}
        {tab === "retention" && <RetentionTab />}
        {tab === "tracking" && <TrackingTab />}
        {tab === "rate-limits" && <RateLimitsTab />}
        {tab === "audit" && <AuditTab />}
      </div>
    </div>
  );
}
