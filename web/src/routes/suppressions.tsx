import { Ban, Plus, Trash2 } from "lucide-react";
import { useMemo, useState, type FormEvent } from "react";
import { useSearchParams } from "react-router";
import { toast } from "sonner";

import { ApiError, type Schemas } from "@/api/client";
import { useCreateSuppression, useDeleteSuppression, useSuppressions } from "@/api/queries";
import { Mark, Status } from "@/components/brand/marks";
import { CurlButton, Empty, ErrorState, Loading, PageHead } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { formatRelative } from "@/lib/format";

type Suppression = Schemas["Suppression"];
type SuppressionType = Schemas["SuppressionType"];
type TargetKind = "address" | "domain";

const TYPE_META: Record<SuppressionType, { status: string; label: string; help: string }> = {
  bounce: { status: "bounced", label: "Bounce", help: "A recipient or server permanently rejected mail." },
  complaint: { status: "complained", label: "Complaint", help: "The recipient reported the mail as spam." },
  manual: { status: "suppressed", label: "Manual", help: "An operator added this entry." },
};
const TYPES: SuppressionType[] = ["bounce", "complaint", "manual"];
const isType = (v: string | null): v is SuppressionType => TYPES.some((t) => t === v);
const targetOf = (s: Suppression) => s.address ?? s.domain ?? "";

function errorText(err: unknown) {
  return err instanceof ApiError ? `${err.message} (${err.code})` : "The request failed.";
}

function Choice<T extends string>({ value, choices, onChange, label }: { value: T; choices: { value: T; label: string; help?: string }[]; onChange: (v: T) => void; label: string }) {
  return (
    <div className="facets" role="group" aria-label={label}>
      {choices.map((choice) => (
        <button key={choice.value} type="button" className="chip" aria-pressed={choice.value === value} title={choice.help} onClick={() => onChange(choice.value)} data-testid={`${label}-${choice.value}`}>
          {choice.label}
        </button>
      ))}
    </div>
  );
}

function AddSuppressionDialog({ open, onOpenChange }: { open: boolean; onOpenChange: (open: boolean) => void }) {
  const create = useCreateSuppression();
  const [kind, setKind] = useState<TargetKind>("address");
  const [type, setType] = useState<SuppressionType>("manual");
  const [target, setTarget] = useState("");
  const [reason, setReason] = useState("");
  const [notes, setNotes] = useState("");
  const [error, setError] = useState<string | null>(null);

  const reset = () => {
    setKind("address");
    setType("manual");
    setTarget("");
    setReason("");
    setNotes("");
    setError(null);
  };
  const close = (next: boolean) => {
    onOpenChange(next);
    if (!next) reset();
  };
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    const body: Schemas["CreateSuppressionRequest"] = {
      type,
      reason: reason.trim(),
      ...(notes.trim() ? { notes: notes.trim() } : {}),
      ...(kind === "address" ? { address: target.trim() } : { domain: target.trim() }),
    };
    try {
      const created = await create.mutateAsync(body);
      toast.success("Suppression added", { description: targetOf(created) });
      close(false);
    } catch (err) {
      setError(errorText(err));
    }
  };

  return (
    <Dialog open={open} onOpenChange={close}>
      <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-lg" data-testid="add-suppression-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">Add suppression</DialogTitle>
          <DialogDescription>herald checks suppressions when a send is accepted and again before every provider handoff.</DialogDescription>
        </DialogHeader>
        <form id="add-suppression-form" className="grid gap-4" onSubmit={(e) => void submit(e)}>
          <div className="field">
            <span className="field-label">Suppress</span>
            <Choice label="kind" value={kind} onChange={setKind} choices={[{ value: "address", label: "Address", help: "One mailbox, normalized to lowercase." }, { value: "domain", label: "Domain", help: "The exact recipient domain; subdomains stay separate." }]} />
          </div>
          <div className="field">
            <Label htmlFor="suppression-target">{kind === "address" ? "Email address" : "Domain"}</Label>
            <Input id="suppression-target" required value={target} onChange={(e) => setTarget(e.target.value)} placeholder={kind === "address" ? "customer@example.com" : "example.com"} data-testid="suppression-target" />
            {kind === "domain" && <p className="field-help">Exact match only. A domain entry does not suppress its subdomains.</p>}
          </div>
          <div className="field">
            <span className="field-label">Type</span>
            <Choice label="type" value={type} onChange={setType} choices={TYPES.map((t) => ({ value: t, label: TYPE_META[t].label, help: TYPE_META[t].help }))} />
          </div>
          <div className="field">
            <Label htmlFor="suppression-reason">Reason</Label>
            <Input id="suppression-reason" required value={reason} onChange={(e) => setReason(e.target.value)} placeholder="Imported hard bounce" data-testid="suppression-reason" />
          </div>
          <div className="field">
            <Label htmlFor="suppression-notes">Notes <span className="text-fg-subtle">optional</span></Label>
            <Input id="suppression-notes" value={notes} onChange={(e) => setNotes(e.target.value)} placeholder="Where this entry came from" data-testid="suppression-notes" />
          </div>
          {error && <p className="text-sm text-gules-text" role="alert">{error}</p>}
        </form>
        <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
          <Button variant="secondary" onClick={() => close(false)}>Cancel</Button>
          <Button type="submit" form="add-suppression-form" disabled={create.isPending || target.trim() === "" || reason.trim() === ""} data-testid="create-suppression-submit">
            {create.isPending ? "Adding" : "Add suppression"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function RemoveSuppressionDialog({ suppression, onClose }: { suppression: Suppression | null; onClose: () => void }) {
  const remove = useDeleteSuppression();
  const [error, setError] = useState<string | null>(null);
  const close = () => {
    setError(null);
    onClose();
  };
  const submit = async () => {
    if (!suppression) return;
    setError(null);
    try {
      await remove.mutateAsync(suppression.id);
      toast.success("Suppression removed", { description: targetOf(suppression) });
      close();
    } catch (err) {
      setError(errorText(err));
    }
  };

  return (
    <Dialog open={suppression !== null} onOpenChange={(open) => { if (!open) close(); }}>
      <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md" data-testid="remove-suppression-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">Remove {suppression ? targetOf(suppression) : "suppression"}</DialogTitle>
          <DialogDescription>
            herald can hand later mail for this recipient or domain to a provider again. Existing suppressed emails stay in the log.
          </DialogDescription>
        </DialogHeader>
        {suppression?.type === "complaint" && (
          <div className="notice t-purpure">
            <div className="title">This was a spam complaint</div>
            <p className="text">Sending to someone who marked you as spam hurts every sender on this domain.</p>
          </div>
        )}
        {error && <p className="text-sm text-gules-text" role="alert">{error}</p>}
        <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
          <Button variant="secondary" onClick={close}>Cancel</Button>
          <Button variant="danger" onClick={() => void submit()} disabled={remove.isPending} data-testid="confirm-remove-suppression">
            {remove.isPending ? "Removing" : "Remove suppression"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export default function Suppressions() {
  const suppressions = useSuppressions();
  const [params, setParams] = useSearchParams();
  const rawType = params.get("type");
  const filter = isType(rawType) ? rawType : "";
  const [adding, setAdding] = useState(false);
  const [removing, setRemoving] = useState<Suppression | null>(null);
  const list = useMemo(() => suppressions.data?.data ?? [], [suppressions.data]);
  const counts = useMemo(() => {
    const out: Record<SuppressionType, number> = { bounce: 0, complaint: 0, manual: 0 };
    for (const s of list) out[s.type] += 1;
    return out;
  }, [list]);
  const rows = filter ? list.filter((s) => s.type === filter) : list;
  const query = filter ? `?type=${encodeURIComponent(filter)}` : "";
  const setFilter = (type: SuppressionType | "") => {
    const next = new URLSearchParams(params);
    if (type) next.set("type", type);
    else next.delete("type");
    setParams(next, { replace: true });
  };

  if (suppressions.isError) return <ErrorState error={suppressions.error} retry={() => void suppressions.refetch()} />;
  if (!suppressions.data) return <Loading rows={4} />;

  return (
    <>
      <PageHead
        title="Suppressions"
        sub="Addresses and domains herald will not hand to a provider. Every recipient is checked at acceptance and again before handoff."
        actions={
          <>
            <CurlButton path={`/v1/suppressions${query}`} />
            <Button onClick={() => setAdding(true)} data-testid="open-add-suppression"><Plus />Add suppression</Button>
          </>
        }
      />
      <div className="filterbar">
        <div className="facets" role="group" aria-label="Suppression type">
          <button type="button" className="chip" aria-pressed={filter === ""} onClick={() => setFilter("")}>All <span className="n">{list.length}</span></button>
          {TYPES.map((type) => (
            <button key={type} type="button" className="chip" aria-pressed={filter === type} onClick={() => setFilter(type)} data-testid={`filter-${type}`}>
              <Mark status={TYPE_META[type].status} label="" />
              {TYPE_META[type].label} <span className="n">{counts[type]}</span>
            </button>
          ))}
        </div>
      </div>
      {list.length === 0 ? (
        <Empty title="No suppressions yet" action={<Button onClick={() => setAdding(true)}><Plus />Add suppression</Button>}>
          herald adds hard bounces itself when a provider proves a recipient is undeliverable. Add manual or imported entries here when you need them.
        </Empty>
      ) : rows.length === 0 ? (
        <Empty title="No suppressions match" action={<Button variant="secondary" onClick={() => setFilter("")}>Clear filters</Button>}>
          Nothing is suppressed as {filter === "complaint" ? "a complaint" : filter === "bounce" ? "a bounce" : "manual"} in this project.
        </Empty>
      ) : (
        <section className="section" aria-labelledby="suppressions-heading">
          <div className="section-head">
            <h2 id="suppressions-heading">Blocked recipients</h2>
            <span className="meta">{rows.length} shown{filter ? ` of ${list.length}` : ""}</span>
          </div>
          <table className="table table-stack table-plain" aria-label="Suppressions" data-testid="suppressions-table">
            <colgroup>
              <col style={{ width: 132 }} />
              <col />
              <col style={{ width: "34%" }} />
              <col style={{ width: 128 }} />
              <col style={{ width: 148 }} />
            </colgroup>
            <thead>
              <tr>
                <th>Type</th>
                <th>Address or domain</th>
                <th data-sm="hide">Reason</th>
                <th className="num" data-sm="hide">Added</th>
                <th className="num" data-sm="end"><span className="sr-only">Actions</span></th>
              </tr>
            </thead>
            <tbody>
              {rows.map((s) => (
                <tr key={s.id} data-testid="suppression-row">
                  <td><Status status={TYPE_META[s.type].status}>{TYPE_META[s.type].label}</Status></td>
                  <td>
                    <div className="two">
                      <span className="mono">{targetOf(s)}</span>
                      <span className="s">{s.address ? "Address" : "Domain"}</span>
                    </div>
                  </td>
                  <td data-sm="hide">
                    <div className="two">
                      <span>{s.reason}</span>
                      <span className="s">{s.notes ?? "No notes"}</span>
                    </div>
                  </td>
                  <td className="num subtle" data-sm="hide" title={s.created_at}>{formatRelative(s.created_at)}</td>
                  <td className="num" data-sm="end">
                    <Button variant="danger" size="sm" onClick={() => setRemoving(s)} data-testid={`remove-${s.id}`}>
                      <Trash2 />Remove
                    </Button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
          <div className="list-foot">
            <span><Ban size={14} /> Suppressions are project-scoped. Exact addresses win over domain entries.</span>
          </div>
        </section>
      )}
      <AddSuppressionDialog open={adding} onOpenChange={setAdding} />
      <RemoveSuppressionDialog suppression={removing} onClose={() => setRemoving(null)} />
    </>
  );
}
