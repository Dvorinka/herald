import { useState, type FormEvent } from "react";
import { Link, useSearchParams } from "react-router";
import { toast } from "sonner";

import { ApiError, type Schemas } from "@/api/client";
import { useAuditEvents, useMe, useRetentionSettings, useUpdateRetentionSettings } from "@/api/queries";
import { CurlButton, Empty, ErrorState, Loading, PageHead, Seg, Tabs } from "@/components/common";
import { actorLabel } from "@/components/timeline";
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
    <dl className="kv" data-testid="project-info">
      <div><dt>Name</dt><dd>{p.name}</dd></div>
      <div><dt>Slug</dt><dd className="mono">{p.slug}</dd></div>
      <div><dt>Project ID</dt><dd className="mono">{p.id}</dd></div>
      <div><dt>Your role</dt><dd>{p.role}</dd></div>
      <div><dt>Domains</dt><dd>{p.domains}</dd></div>
    </dl>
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
        {body !== null && <CurlButton method="PATCH" path="/v1/settings/retention" body={body} />}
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
        <CurlButton path={`/v1/events?limit=50${type ? `&type=${encodeURIComponent(type)}` : ""}`} />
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
          <table className="table table-stack audit-log" aria-label="Audit log" data-testid="audit-table">
            <thead>
              <tr><th scope="col">When</th><th scope="col">Event</th><th scope="col">Subject</th><th scope="col">Detail</th><th scope="col">Actor</th></tr>
            </thead>
            <tbody>
              {events.map((e) => {
                const route = routeForId(e.subject_id);
                return (
                  <tr key={e.id}>
                    <td data-label="When" className="whitespace-nowrap"><time title={e.created_at}>{formatRelative(e.created_at)}</time></td>
                    <td data-label="Event" className="mono break-all">{e.type}</td>
                    <td data-label="Subject" className="mono break-all">
                      {route ? <Link className="link" to={`/p/${project}/${route}`}>{e.subject_id}</Link> : e.subject_id}
                    </td>
                    <td data-label="Detail">{e.detail ?? ""}</td>
                    <td data-label="Actor">{actorLabel(e) ?? "—"}</td>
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
        actions={tab === "retention" ? <CurlButton path="/v1/settings/retention" /> : undefined}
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
