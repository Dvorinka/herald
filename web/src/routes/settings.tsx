import { useState, type FormEvent } from "react";
import { Link, useSearchParams } from "react-router";
import { toast } from "sonner";

import { ApiError, type Schemas } from "@/api/client";
import { useAuditEvents, useMe, useProjectRecord, useProviders, useRetentionSettings, useSetProjectDefaultProvider, useUpdateRetentionSettings } from "@/api/queries";
import { Empty, ErrorState, Loading, PageHead, Seg, Tabs } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { formatRelative } from "@/lib/format";
import { useProject } from "@/lib/project";
import { routeForId } from "@/shell/nav";

type Tab = "project" | "retention" | "audit";
type Retention = Schemas["RetentionSettings"];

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

/** The PATCH body for a changed default provider (`""` in the select means the instance provider), or null when unchanged. */
export function defaultProviderBody(cur: string | null | undefined, choice: string): Schemas["UpdateProjectRequest"] | null {
  const next = choice === "" ? null : choice;
  return next === (cur ?? null) ? null : { default_provider_id: next };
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
      </div>
    </form>
  );
}

const AUDIT_FILTERS: { value: string; label: string }[] = [
  { value: "", label: "All events" },
  { value: "email.*", label: "Emails" },
  { value: "inbound.*", label: "Inbound" },
  { value: "webhook.*", label: "Webhooks" },
  { value: "domain.*", label: "Domains" },
];

function AuditTab() {
  const project = useProject();
  const [type, setType] = useState("");
  const q = useAuditEvents(type);
  const events = q.data?.pages.flatMap((pg) => pg.data) ?? [];

  return (
    <div>
      <div className="actions">
        <Seg value={type} options={AUDIT_FILTERS} onChange={setType} label="Filter audit events by type" />
      </div>
      {q.isError ? (
        <ErrorState error={q.error} retry={() => void q.refetch()} />
      ) : !q.data ? (
        <Loading rows={4} />
      ) : events.length === 0 ? (
        <Empty title="No events yet">
          <p>Nothing has happened in this project{type ? ` matching ${type}` : ""}.</p>
        </Empty>
      ) : (
        <>
          <table className="table table-stack" aria-label="Audit log" data-testid="audit-table">
            <thead>
              <tr><th scope="col">When</th><th scope="col">Event</th><th scope="col">Subject</th><th scope="col">Detail</th></tr>
            </thead>
            <tbody>
              {events.map((e) => {
                const route = routeForId(e.subject_id);
                return (
                  <tr key={e.id}>
                    <td data-label="When" className="whitespace-nowrap"><time title={e.created_at}>{formatRelative(e.created_at)}</time></td>
                    <td data-label="Event" className="mono">{e.type}</td>
                    <td data-label="Subject" className="mono">
                      {route ? <Link className="link" to={`/p/${project}/${route}`}>{e.subject_id}</Link> : e.subject_id}
                    </td>
                    <td data-label="Detail">{e.detail ?? ""}</td>
                  </tr>
                );
              })}
            </tbody>
          </table>
          {q.hasNextPage && (
            <div className="actions">
              <Button variant="secondary" data-testid="audit-more" disabled={q.isFetchingNextPage} onClick={() => void q.fetchNextPage()}>
                {q.isFetchingNextPage ? "Loading…" : "Load more events"}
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
  const tab: Tab = raw === "retention" || raw === "audit" ? raw : "project";
  return (
    <div>
      <PageHead
        title="Settings"
        sub={tab === "retention"
          ? "How long herald keeps message bodies for this project."
          : tab === "audit"
            ? "Every event in this project, newest first."
            : "This project, as the API sees it."}
      />
      <Tabs
        label="Settings sections"
        value={tab}
        onChange={(t) => setSearchParams(t === "project" ? {} : { tab: t })}
        tabs={[
          { value: "project", label: "Project" },
          { value: "retention", label: "Retention" },
          { value: "audit", label: "Audit log" },
        ]}
      />
      {tab === "project" && <ProjectTab />}
      {tab === "retention" && <RetentionTab />}
      {tab === "audit" && <AuditTab />}
    </div>
  );
}
