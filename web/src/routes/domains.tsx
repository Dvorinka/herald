import { useState, type FormEvent } from "react";
import { Plus } from "lucide-react";
import { Navigate, useNavigate, useParams } from "react-router";
import { toast } from "sonner";

import { ApiError, type Schemas } from "@/api/client";
import { useDeleteDomain, useDomainRecords, useDomains, useUpdateDomain } from "@/api/queries";
import { Seal } from "@/components/brand/devices";
import { Mark } from "@/components/brand/marks";
import { CurlButton, Empty, ErrorState, Loading, PageHead } from "@/components/common";
import { DnsActions, DnsRecords, ProviderInstructions } from "@/components/dns-records";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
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
        {d.dkim_public_key && d.dkim_selector ? (
          <p className="subtle text-sm">DKIM: {d.dkim_selector}._domainkey.{d.name}</p>
        ) : null}
        <div className="mt-6">
          <DnsActions id={d.id} records={records} checkedAt={d.checked_at} every={done ? null : 60_000} />
        </div>
      </div>
    </section>
  );
}

/** Sending/receiving switches (ui.md section 7 domain edit). A domain doing neither is refused by the API. */
function DomainSwitches({ d }: { d: Domain }) {
  const upd = useUpdateDomain();
  const [error, setError] = useState<string | null>(null);
  const toggle = async (body: Schemas["UpdateDomainRequest"]) => {
    setError(null);
    try {
      await upd.mutateAsync({ id: d.id, body });
      toast.success("Domain updated", { description: d.name });
    } catch (err) {
      setError(err instanceof ApiError ? `${err.message} (${err.code})` : "The request failed.");
    }
  };
  return (
    <section className="section">
      <div className="section-head">
        <h2>Role</h2>
      </div>
      <label className="subtle text-sm">
        <input type="checkbox" checked={d.sending} disabled={upd.isPending} onChange={() => void toggle({ sending: !d.sending })} data-testid="domain-sending" /> Sending
      </label>
      <label className="subtle text-sm">
        <input type="checkbox" checked={d.receiving} disabled={upd.isPending} onChange={() => void toggle({ receiving: !d.receiving })} data-testid="domain-receiving" /> Receiving
      </label>
      {error && (
        <p className="text-sm text-gules-text" role="alert">
          {error}
        </p>
      )}
    </section>
  );
}

/** Delete domain behind a typed confirmation (ui.md 2.7 and 3.5). */
function DeleteDomain({ d }: { d: Domain }) {
  const project = useProject();
  const navigate = useNavigate();
  const del = useDeleteDomain();
  const [open, setOpen] = useState(false);
  const [typed, setTyped] = useState("");
  const [error, setError] = useState<string | null>(null);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    try {
      await del.mutateAsync(d.id);
      setOpen(false);
      toast.success("Domain deleted", { description: d.name });
      void navigate(`/p/${project}/domains`);
    } catch (err) {
      setError(err instanceof ApiError ? `${err.message} (${err.code})` : "The request failed.");
    }
  };

  return (
    <section className="section">
      <div className="section-head">
        <h2>Delete domain</h2>
      </div>
      <p className="subtle text-sm">
        Removing {d.name} deletes its DNS verification state and herald DKIM key. Mail already sent from it keeps its
        history.
      </p>
      <div className="mt-4">
        <Button
          variant="danger"
          data-testid="delete-domain"
          onClick={() => {
            setTyped("");
            setError(null);
            setOpen(true);
          }}
        >
          Delete domain
        </Button>
      </div>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md" data-testid="delete-domain-dialog">
          <DialogHeader>
            <DialogTitle className="text-lg font-semibold">Delete {d.name}?</DialogTitle>
            <DialogDescription>
              This cannot be undone. The name can be added again afterwards, with a fresh DKIM key.
            </DialogDescription>
          </DialogHeader>
          <form className="grid gap-4" id="delete-domain-form" onSubmit={(e) => void submit(e)}>
            <div className="field">
              <Label htmlFor="dd-confirm">Type {d.name} to confirm</Label>
              <Input
                id="dd-confirm"
                autoComplete="off"
                spellCheck={false}
                value={typed}
                onChange={(e) => setTyped(e.target.value)}
                data-testid="delete-domain-confirm"
              />
            </div>
            {error && (
              <p className="text-sm text-gules-text" role="alert">
                {error}
              </p>
            )}
          </form>
          <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
            <Button variant="secondary" onClick={() => setOpen(false)}>
              Cancel
            </Button>
            <Button
              type="submit"
              form="delete-domain-form"
              variant="danger"
              disabled={typed !== d.name || del.isPending}
              data-testid="delete-domain-submit"
            >
              Delete domain
            </Button>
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
              <DomainSwitches d={d} />
              <DeleteDomain d={d} />
            </>
          )}
        </>
      )}
    </>
  );
}
