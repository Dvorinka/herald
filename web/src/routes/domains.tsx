import { Plus } from "lucide-react";
import { useState } from "react";
import { Navigate, useNavigate, useParams } from "react-router";
import { toast } from "sonner";

import { ApiError, type Schemas } from "@/api/client";
import { useDomainRecords, useDomains, useProviders, useUpdateDomain } from "@/api/queries";
import { Seal } from "@/components/brand/devices";
import { Mark } from "@/components/brand/marks";
import { CurlButton, Empty, ErrorState, Loading, PageHead, Seg } from "@/components/common";
import { DnsActions, DnsRecords, ProviderInstructions } from "@/components/dns-records";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { outstanding } from "@/lib/dns";
import { useProject } from "@/lib/project";
import { statusOf } from "@/lib/status";

type Domain = Schemas["Domain"];
type Rec = Schemas["DnsRecord"];

const role = (d: Domain) => (d.sending && d.receiving ? "sending and receiving" : d.receiving ? "receiving" : d.sending ? "sending" : "paused");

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

function SendingSettings({ d }: { d: Domain }) {
  const providers = useProviders();
  const update = useUpdateDomain();
  const [open, setOpen] = useState(false);
  const [sending, setSending] = useState(d.sending);
  const [receiving, setReceiving] = useState(d.receiving);
  const [providerChoice, setProviderChoice] = useState(d.provider_id ?? "");
  const providerRows = providers.data?.data ?? [];
  const selected = providerRows.find((p) => p.id === d.provider_id);
  const via = selected ? `${selected.name} (${selected.type.toUpperCase()})` : `Instance provider${d.provider ? ` (${d.provider.toUpperCase()})` : ""}`;

  const openDialog = () => {
    setSending(d.sending);
    setReceiving(d.receiving);
    setProviderChoice(d.provider_id ?? "");
    setOpen(true);
  };
  const body: Schemas["UpdateDomainRequest"] = {};
  if (sending !== d.sending) body.sending = sending;
  if (receiving !== d.receiving) body.receiving = receiving;
  const providerValue = providerChoice === "" ? null : providerChoice;
  if (providerValue !== (d.provider_id ?? null)) body.provider_id = providerValue;
  const save = () =>
    update.mutate(
      { id: d.id, body },
      {
        onSuccess: () => {
          setOpen(false);
          toast.success("Domain updated", { description: d.name });
        },
        onError: (err) => toast.error("Update failed", { description: err instanceof ApiError ? err.message : "The request failed." }),
      },
    );

  return (
    <section className="section" data-testid="sending-settings">
      <div className="section-head">
        <h2>Sending settings</h2>
        <span className="meta">{role(d)}</span>
        <Button variant="secondary" size="sm" onClick={openDialog} data-testid="edit-sending">Edit sending</Button>
      </div>
      <p className="field-help">
        Sending {d.sending ? "on" : "off"}: {d.sending ? "live sends from this domain are accepted." : "live sends are refused at acceptance and queued mail fails at handoff; test-mode sends still record in the sandbox."}{" "}
        Receiving {d.receiving ? "on" : "off"}: {d.receiving ? "pushed inbound is stored." : "pushes to this domain are refused before storage, so the pusher keeps the message."} Provider: {via}.
      </p>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md" data-testid="domain-edit-dialog">
          <DialogHeader>
            <DialogTitle className="text-lg font-semibold">Edit sending for {d.name}</DialogTitle>
            <DialogDescription>The domain name cannot change. Turning sending or receiving off takes effect on the next send or push.</DialogDescription>
          </DialogHeader>
          <div className="field">
            <span className="field-label">Sending</span>
            <Seg label="Sending" value={sending ? "on" : "off"} onChange={(v) => setSending(v === "on")} options={[{ value: "on", label: "On" }, { value: "off", label: "Off" }]} />
            <span className="field-help">Off refuses live-key sends from this domain. Test-mode sends still record in the sandbox.</span>
          </div>
          <div className="field">
            <span className="field-label">Receiving</span>
            <Seg label="Receiving" value={receiving ? "on" : "off"} onChange={(v) => setReceiving(v === "on")} options={[{ value: "on", label: "On" }, { value: "off", label: "Off" }]} />
            <span className="field-help">Off refuses pushed inbound for this domain before storage; the pusher keeps the message and can retry.</span>
          </div>
          <div className="field">
            <label className="field-label" htmlFor="domain-provider">Provider</label>
            <select
              id="domain-provider"
              className="h-10 w-full min-w-0 rounded-md border border-border-strong bg-bg px-3 text-md text-fg"
              value={providerChoice}
              onChange={(e) => setProviderChoice(e.target.value)}
              data-testid="domain-provider"
            >
              <option value="">Instance provider</option>
              {providerRows.map((p) => (
                <option key={p.id} value={p.id}>{p.name} ({p.type.toUpperCase()})</option>
              ))}
            </select>
            <span className="field-help">request → domain → project → instance. Switching provider returns the domain to pending until DNS is re-checked.</span>
          </div>
          <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
            <Button variant="secondary" onClick={() => setOpen(false)}>Cancel</Button>
            <Button onClick={save} disabled={update.isPending || Object.keys(body).length === 0} data-testid="domain-edit-save">{update.isPending ? "Saving" : "Save changes"}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </section>
  );
}

export default function Domains() {
  const { id } = useParams();
  const project = useProject();
  const navigate = useNavigate();
  const domains = useDomains();
  const records = useDomainRecords(id);
  const list = domains.data?.data ?? [];
  const setup = () => void navigate(`/p/${project}/setup`);

  if (domains.isError) return <ErrorState error={domains.error} retry={() => void domains.refetch()} />;
  if (!domains.data) return <Loading rows={4} />;
  if (!id && list.length > 0) {
    // Open the domain that needs attention first.
    const first = list.find((d) => d.status !== "verified") ?? list[0];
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
            {list.map((x) => (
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
              <SendingSettings d={d} />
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
