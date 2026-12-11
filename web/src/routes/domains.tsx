import { Plus } from "lucide-react";
import { Navigate, useNavigate, useParams, useSearchParams } from "react-router";

import type { Schemas } from "@/api/client";
import { useDomainRecords, useDomains } from "@/api/queries";
import { Seal } from "@/components/brand/devices";
import { Mark } from "@/components/brand/marks";
import { CurlButton, Empty, ErrorState, Loading, PageHead } from "@/components/common";
import { DnsActions, DnsRecords, ProviderInstructions } from "@/components/dns-records";
import { Button } from "@/components/ui/button";
import { outstanding } from "@/lib/dns";
import { useProject } from "@/lib/project";
import { statusOf } from "@/lib/status";

type Domain = Schemas["Domain"];
type Rec = Schemas["DnsRecord"];

const role = (d: Domain) => (d.sending && d.receiving ? "sending and receiving" : d.receiving ? "receiving" : "sending");

export interface VerifyCopy {
  title: string;
  text: string;
}

/** The headline and explanation for where verification stands, in plain words. */
export function verifyCopy(d: Domain, records: Rec[]): VerifyCopy {
  const left = outstanding(records);
  const n = records.filter((r) => r.required).length;
  const goal = d.sending ? `herald starts sending from ${d.name}` : `Mail to ${d.name} reaches herald`;
  if (left.length === 0) {
    return {
      title: `${d.name} is verified`,
      text: d.sending ? (d.provider === "ses" ? `All ${n} records herald can check resolve. SES signs after its identity and Easy DKIM setup are complete in AWS.` : `All ${n} required records resolve, so herald can sign and send from ${d.name}.`) : `The MX record resolves, so mail to ${d.name} reaches herald.`,
    };
  }
  if (d.status === "failing") {
    return {
      title: left.length === 1 ? `${left[0]?.purpose ?? "A record"} stopped resolving` : `${left.length} records stopped resolving`,
      text: `herald found ${left.length === 1 ? "it" : "them"} before, but not on the last check. Put ${left.length === 1 ? "it" : "them"} back at your DNS host; receivers may reject mail from ${d.name} until then.`,
    };
  }
  return {
    title: left.length === 1 ? `${left[0]?.purpose ?? "One record"} is missing` : left.length === n ? `Add ${n} records to verify ${d.name}` : `${left.length} records are missing`,
    text: d.provider === "ses" && d.sending
      ? `Add ${left.length === 1 ? "it" : "them"} at your DNS host. This completes herald's local DNS check; finish the SES identity and Easy DKIM steps below before sending. Most hosts publish within minutes, some take up to a day.`
      : `Add ${left.length === 1 ? "it" : "them"} at your DNS host. ${goal} as soon as all ${n} resolve. Most hosts publish within minutes, some take up to a day.`,
  };
}

function Verify({ d, records }: { d: Domain; records: Rec[] }) {
  const s = statusOf(d.status);
  const done = d.status === "verified";
  const copy = verifyCopy(d, records);
  const via = d.provider ? `${d.sending ? "Sending" : "Receiving"} through ${d.provider.toUpperCase()}${d.region ? `, ${d.region}` : ""}` : `For ${role(d)}`;
  return (
    <section className="card verify" aria-label="Verification" data-testid="verify">
      <Seal of={d.records_required} done={d.records_found} tincture={d.status === "failing" ? "gules" : "vert"}>
        <div className="figure">{d.records_found}<small>/{d.records_required}</small></div>
        <div className="figure-l">records found</div>
      </Seal>
      <div className="min-w-0">
        <div className="eyebrow-st">
          <span className={`pill t-${s.tincture}`}><Mark status={d.status} label="" />{done ? "Verified" : d.status === "failing" ? "Failing" : "Not verified yet"}</span>
          <span className="subtle text-sm">{via}</span>
        </div>
        <h2>{copy.title}</h2>
        <p>{copy.text}</p>
        <div className="mt-6">
          <DnsActions id={d.id} records={records} checkedAt={d.checked_at} every={done ? null : 60_000} />
        </div>
      </div>
    </section>
  );
}

export default function Domains() {
  const { id } = useParams();
  const project = useProject();
  const navigate = useNavigate();
  const domains = useDomains();
  const records = useDomainRecords(id);
  const [params, setParams] = useSearchParams();
  const q = (params.get("q") ?? "").toLowerCase();
  const list = domains.data?.data ?? [];
  const shown = q ? list.filter((d) => d.name.toLowerCase().includes(q)) : list;
  const setup = () => void navigate(`/p/${project}/setup`);

  if (domains.isError) return <ErrorState error={domains.error} retry={() => void domains.refetch()} />;
  if (!domains.data) return <Loading rows={4} />;
  if (q && shown.length === 0 && !id) {
    return (
      <Empty title="No domains match" action={<Button variant="secondary" onClick={() => setParams({}, { replace: true })}>Show all</Button>}>
        Nothing matching “{params.get("q")}”. Widen the filter to see every domain in this project.
      </Empty>
    );
  }
  if (!id && shown.length > 0) {
    // Open the domain that needs attention first.
    const first = shown.find((d) => d.status !== "verified") ?? shown[0];
    if (first) return <Navigate to={first.id} replace />;
  }
  // The verify call keeps the list fresh; the records response carries the newest copy.
  const d = records.data?.domain ?? list.find((x) => x.id === id);

  return (
    <>
      <PageHead title="Domains" sub="Where herald sends from and receives at." actions={id && <CurlButton path={`/v1/domains/${id}/records`} />} />
      {list.length === 0 ? (
        <Empty title="No domains yet" action={<Button onClick={setup}><Plus />Add a domain</Button>}>
          herald sends from domains you verify. Add one and herald lists the DNS records to publish.
        </Empty>
      ) : (
        <>
          <nav className="switcher" aria-label="Domains">
            {shown.map((x) => (
              <button key={x.id} type="button" className="chip" aria-pressed={x.id === id} onClick={() => void navigate(`/p/${project}/domains/${x.id}`, { replace: true })} data-testid="domain-chip">
                <Mark status={x.status} label="" />
                {x.name}
                {!x.sending && <span className="sub">receiving</span>}
              </button>
            ))}
            <button type="button" className="chip add" onClick={setup}><Plus size={16} />Add domain</button>
          </nav>
          {!d ? (
            <ErrorState error={new Error("This domain is not in this project.")} />
          ) : records.isError ? (
            <ErrorState error={records.error} retry={() => void records.refetch()} />
          ) : !records.data ? (
            <Loading rows={4} />
          ) : (
            <>
              <Verify d={d} records={records.data.records} />
              <ProviderInstructions instructions={records.data.instructions} />
              <section className="section">
                <div className="section-head">
                  <h2>DNS records</h2>
                  <span className="meta">
                    {records.data.records.filter((r) => r.required).length} required
                    {records.data.records.some((r) => !r.required) && `, ${records.data.records.filter((r) => !r.required).length} recommended`}
                  </span>
                </div>
                <DnsRecords records={records.data.records} />
              </section>
            </>
          )}
        </>
      )}
    </>
  );
}
