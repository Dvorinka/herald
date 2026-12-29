import { Ban, Download, Plus, Search, Trash2, Upload } from "lucide-react";
import { useMemo, useRef, useState, type FormEvent } from "react";
import { useSearchParams } from "react-router";
import { toast } from "sonner";

import { ApiError, scoped, type Schemas } from "@/api/client";
import { useCreateSuppression, useDeleteSuppression, useImportSuppressions, useSuppressions } from "@/api/queries/suppressions";
import { Kbd, Mark, Status } from "@/components/brand/marks";
import { Mix } from "@/components/brand/mix";
import type { Tincture } from "@/lib/status";
import { CurlButton, Empty, ErrorState, Loading, PageHead, Seg } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { formatNumber, formatRelative } from "@/lib/format";
import { t, tn, tText, useLocale } from "@/lib/i18n";
import { useListKeys } from "@/lib/keyboard";
import { useProject } from "@/lib/project";
import { normalizeE164 } from "@/lib/voice";
import {
  parseSuppressionCsv,
  previewSuppressionImport,
  type SuppressionType,
} from "@/lib/suppression-import";

type Suppression = Schemas["Suppression"];
type TargetKind = "address" | "domain";

const TYPE_META: Record<SuppressionType, { status: string; label: string; help: string }> = {
  bounce: { status: "bounced", label: "Bounce", help: "A recipient or server permanently rejected mail." },
  complaint: { status: "complained", label: "Complaint", help: "The recipient reported the mail as spam." },
  manual: { status: "suppressed", label: "Manual", help: "An operator added this entry." },
  sms: { status: "suppressed", label: "SMS", help: "An SMS provider permanently rejected this number." },
  voice: { status: "suppressed", label: "Voice DNC", help: "A voice call must never dial this number." },
};
// The same tinctures as the marks in the list below.
const MIX_TINCTURE: Record<SuppressionType, Tincture> = { bounce: "gules", complaint: "purpure", manual: "azure", sms: "vert", voice: "or" };
const TYPES: SuppressionType[] = ["bounce", "complaint", "manual", "sms", "voice"];
const isType = (v: string | null): v is SuppressionType => TYPES.some((x) => x === v);
const targetOf = (s: Suppression) => s.address ?? s.domain ?? "";
const isSimulatorSuppression = (s: Suppression) => {
  const tgt = targetOf(s).toLowerCase();
  return tgt.endsWith("@simulator.amazonses.com") || tgt === "simulator.amazonses.com";
};
const errorText = (err: unknown) => (err instanceof ApiError ? `${err.message} (${err.code})` : t("The request failed."));

function AddSuppressionDialog({ open, onOpenChange }: { open: boolean; onOpenChange: (open: boolean) => void }) {
  useLocale();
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
  const phoneType = type === "sms" || type === "voice";
  const effectiveKind: TargetKind = phoneType ? "address" : kind;
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    if (phoneType && normalizeE164(target) === null) {
      setError(t("Enter a valid E.164 phone number like +14155550132."));
      return;
    }
    const body: Schemas["CreateSuppressionRequest"] = {
      type,
      reason: reason.trim(),
      ...(notes.trim() ? { notes: notes.trim() } : {}),
      ...(effectiveKind === "address"
        ? { address: phoneType ? normalizeE164(target) ?? target.trim() : target.trim() }
        : { domain: target.trim() }),
    };
    try {
      const created = await create.mutateAsync(body);
      toast.success(t("Suppression added"), { description: targetOf(created) });
      close(false);
    } catch (err) {
      setError(errorText(err));
    }
  };

  return (
    <Dialog open={open} onOpenChange={close}>
      <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-lg" data-testid="add-suppression-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{t("Add suppression")}</DialogTitle>
          <DialogDescription>{t("herald checks suppressions when a send is accepted and again before every provider handoff.")}</DialogDescription>
        </DialogHeader>
        <form id="add-suppression-form" className="grid gap-4" onSubmit={(e) => void submit(e)}>
          <div className="field">
            <Label htmlFor="suppression-target">
              {phoneType ? t("Phone number (E.164)") : effectiveKind === "address" ? t("Email address") : t("Domain")}
            </Label>
            <Input
              id="suppression-target"
              required
              value={target}
              onChange={(e) => setTarget(e.target.value)}
              placeholder={phoneType ? "+14155550132" : effectiveKind === "address" ? "customer@example.com" : "example.com"}
              inputMode={phoneType ? "tel" : "text"}
              data-testid="suppression-target"
            />
          </div>
          <div className="field">
            <span className="field-label">{t("Type")}</span>
            <Seg
              label={t("Suppression type")}
              wrap
              value={type}
              onChange={(next) => {
                setType(next);
                if (next === "sms" || next === "voice") setKind("address");
              }}
              options={TYPES.map((x) => ({ value: x, label: tText(TYPE_META[x].label) }))}
            />
            <p className="field-help">{tText(TYPE_META[type].help)}</p>
          </div>
          {!phoneType && (
            <div className="field">
              <span className="field-label">{t("Suppress")}</span>
              <Seg
                label={t("Suppress kind")}
                value={kind}
                onChange={setKind}
                options={[
                  { value: "address", label: t("Address") },
                  { value: "domain", label: t("Domain") },
                ]}
              />
              <p className="field-help">
                {kind === "address"
                  ? t("One mailbox, normalized to its lowercase address.")
                  : t("The exact recipient domain. Subdomains stay separate.")}
              </p>
            </div>
          )}
          {phoneType && (
            <p className="field-help">
              {t("A phone suppression is normalized to E.164 and blocks that exact number before accept and again before handoff.")}
            </p>
          )}
          <div className="field">
            <Label htmlFor="suppression-reason">{t("Reason")}</Label>
            <Input id="suppression-reason" required value={reason} onChange={(e) => setReason(e.target.value)} placeholder="Imported hard bounce" data-testid="suppression-reason" />
          </div>
          <div className="field">
            <Label htmlFor="suppression-notes">
              {t("Notes")} <span className="text-fg-subtle">{t("optional")}</span>
            </Label>
            <Input id="suppression-notes" value={notes} onChange={(e) => setNotes(e.target.value)} placeholder="Where this entry came from" data-testid="suppression-notes" />
          </div>
          {error && <p className="text-sm text-gules-text" role="alert">{error}</p>}
        </form>
        <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
          <Button variant="secondary" onClick={() => close(false)}>{t("Cancel")}</Button>
          <Button type="submit" form="add-suppression-form" disabled={create.isPending || target.trim() === "" || reason.trim() === ""} data-testid="create-suppression-submit">
            {create.isPending ? t("Adding") : t("Add suppression")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function RemoveSuppressionDialog({ suppression, onClose }: { suppression: Suppression | null; onClose: () => void }) {
  useLocale();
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
      toast.success(t("Suppression removed"), { description: targetOf(suppression) });
      close();
    } catch (err) {
      setError(errorText(err));
    }
  };

  return (
    <Dialog open={suppression !== null} onOpenChange={(open) => { if (!open) close(); }}>
      <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md" data-testid="remove-suppression-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{t("Remove {target}", { target: suppression ? targetOf(suppression) : t("suppression") })}</DialogTitle>
          <DialogDescription>{t("herald can hand later mail for this recipient or domain to a provider again. Existing suppressed emails stay in the log.")}</DialogDescription>
        </DialogHeader>
        {suppression?.type === "complaint" && (
          <div className="notice t-purpure">
            <div className="title">{t("This was a spam complaint")}</div>
            <p className="text">{t("Sending to someone who marked you as spam hurts every sender on this domain.")}</p>
          </div>
        )}
        {error && <p className="text-sm text-gules-text" role="alert">{error}</p>}
        <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
          <Button variant="secondary" onClick={close}>{t("Cancel")}</Button>
          <Button variant="danger" onClick={() => void submit()} disabled={remove.isPending} data-testid="confirm-remove-suppression">
            {remove.isPending ? t("Removing") : t("Remove suppression")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function ImportSuppressionDialog({
  open,
  onOpenChange,
  existing,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  existing: Suppression[];
}) {
  useLocale();
  const importSuppressions = useImportSuppressions();
  const [text, setText] = useState("");
  const [defaultReason, setDefaultReason] = useState(() => t("Imported from CSV"));
  const [result, setResult] = useState<Schemas["SuppressionImportResult"] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const file = useRef<HTMLInputElement>(null);

  const preview = useMemo(
    () => previewSuppressionImport(parseSuppressionCsv(text, defaultReason), existing),
    [text, defaultReason, existing],
  );
  const tooMany = preview.toAdd.length > 1000;

  const reset = () => {
    setText("");
    setDefaultReason(t("Imported from CSV"));
    setResult(null);
    setError(null);
  };
  const close = (next: boolean) => {
    onOpenChange(next);
    if (!next) reset();
  };
  const edit = (v: string) => {
    setText(v);
    setResult(null);
    setError(null);
  };
  const submit = async () => {
    setError(null);
    try {
      const res = await importSuppressions.mutateAsync(preview.toAdd.map((r) => r.entry!));
      setResult(res);
      toast.success(t("Suppressions imported"), {
        description: t("{created} added, {existing} already suppressed, {rejected} rejected", { created: formatNumber(res.created), existing: formatNumber(res.existing), rejected: formatNumber(res.invalid.length) }),
      });
    } catch (err) {
      setError(errorText(err));
    }
  };

  return (
    <Dialog open={open} onOpenChange={close}>
      <DialogContent className="max-h-[calc(100vh-2rem)] gap-5 overflow-y-auto rounded-[20px] p-6 sm:max-w-xl" data-testid="import-suppression-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{t("Import CSV")}</DialogTitle>
          <DialogDescription>
            {t("One row per suppression, up to 1000 at a time. A header row may name address, domain, type, reason and notes in any order; without one, rows are target, type, reason, notes, and a target containing @ is an address, otherwise a domain. Rows without a reason take the default below. sms and voice rows take an E.164 phone number in address and reject a domain.")}
          </DialogDescription>
        </DialogHeader>
        <div className="grid gap-4">
          <div className="field">
            <Label htmlFor="import-default-reason">{t("Default reason")}</Label>
            <Input id="import-default-reason" value={defaultReason} onChange={(e) => { setDefaultReason(e.target.value); setResult(null); }} data-testid="import-default-reason" />
          </div>
          <div className="field">
            <Label htmlFor="import-csv">{t("CSV")}</Label>
            <textarea data-slot="textarea"
              id="import-csv"
              value={text}
              onChange={(e) => edit(e.target.value)}
              placeholder={"address,type,reason\ncustomer@example.com,bounce,550 mailbox gone\n+14155550132,voice,DNC request"}
              rows={7}
              className="w-full min-w-0 rounded-md border border-border-strong bg-bg px-3 py-2 font-mono text-sm text-fg transition-[border-color] duration-[120ms] outline-none placeholder:text-fg-subtle focus-visible:border-fg disabled:cursor-not-allowed disabled:opacity-50"
              data-testid="import-csv"
            />
            <div className="flex items-center gap-3">
              <Button variant="secondary" size="sm" onClick={() => file.current?.click()}>
                <Upload />{t("Choose a .csv file")}
              </Button>
              <input
                ref={file}
                type="file"
                accept=".csv,text/csv,text/plain"
                className="hidden"
                aria-label={t("Choose a CSV file")}
                data-testid="import-file"
                onChange={async (e) => {
                  const f = e.target.files?.[0];
                  if (f) edit(await f.text());
                  e.target.value = "";
                }}
              />
              <p className="field-help">{t("The file stays in this browser; only the rows below are sent.")}</p>
            </div>
          </div>
          {text.trim() !== "" && (
            <div data-testid="import-preview">
              <p className="text-sm" role="status">
                <b>{formatNumber(preview.toAdd.length)}</b> {t("to add")}{"\u00B7"} <b>{formatNumber(preview.skipped)}</b> {t("already suppressed")}{"\u00B7"}{" "}
                <b>{formatNumber(preview.invalid.length)}</b> {t("to reject")}
              </p>
              {tooMany && <p className="text-sm text-gules-text" role="alert">{t("Split the file: herald imports at most 1000 suppressions at a time.")}</p>}
              {preview.invalid.slice(0, 5).map((r) => (
                <p key={r.line} className="text-sm text-fg-muted">
                  {t("Line {line}: {error}", { line: r.line, error: r.error ?? "" })}
                </p>
              ))}
              {preview.invalid.length > 5 && <p className="text-sm text-fg-muted">{tn(preview.invalid.length - 5, "And {count} more rejected row.")}</p>}
            </div>
          )}
          {result && (
            <div data-testid="import-result" role="status">
              <p className="text-sm">
                {t("Imported")} <b>{formatNumber(result.created)}</b> {tn(result.created, "new suppression")}. {t("{existing} already suppressed, {rejected} rejected.", { existing: formatNumber(result.existing), rejected: formatNumber(result.invalid.length) })}
              </p>
              {result.invalid.slice(0, 5).map((inv) => (
                <p key={inv.index} className="text-sm text-fg-muted">
                  {t("Line {line}: {error}", { line: preview.toAdd[inv.index]?.line ?? inv.index + 1, error: inv.message })}
                </p>
              ))}
            </div>
          )}
          {error && <p className="text-sm text-gules-text" role="alert">{error}</p>}
        </div>
        <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
          <Button variant="secondary" onClick={() => close(false)} data-testid="close-import">{t("Close")}</Button>
          <Button
            onClick={() => void submit()}
            disabled={importSuppressions.isPending || preview.toAdd.length === 0 || tooMany}
            data-testid="import-submit"
          >
            {importSuppressions.isPending ? t("Importing") : t("Import suppressions")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export default function Suppressions() {
  useLocale();
  const [params, setParams] = useSearchParams();
  const rawType = params.get("type");
  const filter: SuppressionType | undefined = isType(rawType) ? rawType : undefined;
  const q = params.get("q") ?? "";
  const [draft, setDraft] = useState(q);
  const search = useRef<HTMLInputElement>(null);
  // Keep the search box in step with the URL, adjusted during render.
  const [seenQ, setSeenQ] = useState(q);
  if (seenQ !== q) {
    setSeenQ(q);
    setDraft(q);
  }

  // Two reads of the same endpoint: the filtered one drives the table, the
  // unfiltered one counts the facets and knows what an import would skip.
  const all = useSuppressions();
  const filtered = useSuppressions({ type: filter, q });
  const [adding, setAdding] = useState(false);
  const [importing, setImporting] = useState(false);
  const [removing, setRemoving] = useState<Suppression | null>(null);
  const [confirmSimCleanup, setConfirmSimCleanup] = useState(false);
  const [cleaningSim, setCleaningSim] = useState(false);
  const del = useDeleteSuppression();

  // Facet counts come from the server (type_counts on the unfiltered read,
  // complete beyond loaded pages); the import-skip set still covers loaded pages.
  const allList = useMemo(() => all.data?.pages.flatMap((pg) => pg.data) ?? [], [all.data]);
  const simulatorRows = useMemo(() => allList.filter(isSimulatorSuppression), [allList]);
  const rows = useMemo(() => filtered.data?.pages.flatMap((pg) => pg.data) ?? [], [filtered.data]);
  const cleanupSimulators = async () => {
    setCleaningSim(true);
    try {
      for (const s of simulatorRows) await del.mutateAsync(s.id);
      toast.success(tn(simulatorRows.length, "Removed {count} simulator entry"));
      setConfirmSimCleanup(false);
    } catch (err) {
      toast.error(t("Cleanup failed"), { description: errorText(err) });
    } finally {
      setCleaningSim(false);
    }
  };
  const counts: Record<SuppressionType, number> = { bounce: 0, complaint: 0, manual: 0, sms: 0, voice: 0, ...all.data?.pages[0]?.type_counts };
  const total = counts.bounce + counts.complaint + counts.manual + counts.sms + counts.voice;

  // J/K selection mirrors the other lists (#119 hook); Enter opens the
  // remove dialog, the only per-row action. Reset when the filters change,
  // clamp when the selected row is removed - both adjusted during render.
  const [sel, setSel] = useState(0);
  const filterKey = `${filter ?? ""}|${q}`;
  const [filterSeen, setFilterSeen] = useState(filterKey);
  if (filterSeen !== filterKey) {
    setFilterSeen(filterKey);
    setSel(0);
  }
  if (sel >= rows.length && rows.length > 0) setSel(rows.length - 1);

  useListKeys({
    sel,
    count: rows.length,
    onSel: setSel,
    onOpen: () => {
      const row = rows[sel];
      if (row) setRemoving(row);
    },
    onRefresh: () => {
      void filtered.refetch();
      void all.refetch();
    },
    searchRef: search,
    copyId: rows[sel]?.id,
  });

  const setParam = (key: string, value: string) => {
    const next = new URLSearchParams(params);
    if (value) next.set(key, value);
    else next.delete(key);
    setParams(next, { replace: true });
  };
  const query = new URLSearchParams({
    ...(filter ? { type: filter } : {}),
    ...(q ? { q } : {}),
  });
  const curled = query.toString();
  // The server's CSV export (#104) carries the same type/q filters.
  const project = useProject();
  const exportCsv = async () => {
    try {
      const qs = new URLSearchParams({ format: "csv", ...(filter ? { type: filter } : {}), ...(q ? { q } : {}) });
      const res = await fetch(`/v1/suppressions?${qs.toString()}`, { headers: scoped(project), credentials: "include" });
      if (!res.ok) throw new Error(`export: ${res.status}`);
      const url = URL.createObjectURL(await res.blob());
      const a = document.createElement("a");
      a.href = url;
      a.download = "suppressions.csv";
      a.click();
      URL.revokeObjectURL(url);
    } catch {
      toast.error(t("CSV export failed. Try again."));
    }
  };

  if (filtered.isError) return <ErrorState error={filtered.error} retry={() => void filtered.refetch()} />;
  if (!filtered.data || !all.data) return <Loading rows={4} />;

  return (
    <>
      <PageHead
        title={t("Suppressions")}
        sub={t("Blocked addresses and domains. Checked on accept and again before every provider handoff to protect sender reputation.")}
        actions={
          <>
            <CurlButton path={`/v1/suppressions${curled ? `?${curled}` : ""}`} />
            <Button variant="secondary" onClick={() => void exportCsv()} disabled={rows.length === 0} data-testid="export-suppressions">
              <Download />{t("Export")}
            </Button>
            <Button variant="secondary" onClick={() => setImporting(true)} data-testid="open-import-suppression">
              <Upload />{t("Import CSV")}
            </Button>
            <Button onClick={() => setAdding(true)} data-testid="open-add-suppression">
              <Plus />{t("Add suppression")}
            </Button>
          </>
        }
      />
      <div className="filterbar">
        <form
          className="input search"
          role="search"
          onSubmit={(e: FormEvent) => {
            e.preventDefault();
            setParam("q", draft.trim());
          }}
        >
          <Search size={18} className="text-fg-subtle" />
          <input
            ref={search}
            value={draft}
            onChange={(e) => setDraft(e.target.value)}
            onBlur={() => draft.trim() !== q && setParam("q", draft.trim())}
            placeholder={t("Search by address or domain")}
            aria-label={t("Search suppressions")}
            className="h-full min-w-0 flex-1 bg-transparent outline-none placeholder:text-fg-subtle"
            data-testid="suppression-search"
          />
        </form>
        <div className="facets basis-full" role="group" aria-label={t("Suppression type")}>
          <button type="button" className="chip" aria-pressed={filter === undefined} onClick={() => setParam("type", "")}>
            {t("All")} <span className="n">{formatNumber(total)}</span>
          </button>
          {TYPES.map((type) => (
            <button key={type} type="button" className="chip" aria-pressed={filter === type} onClick={() => setParam("type", type)} data-testid={`filter-${type}`}>
              <Mark status={TYPE_META[type].status} label="" />
              {tText(TYPE_META[type].label)} <span className="n">{formatNumber(counts[type])}</span>
            </button>
          ))}
        </div>
      </div>
      {simulatorRows.length > 0 && (
        <div className="notice t-or mt-5" data-testid="simulator-suppressions-notice">
          <div className="title">{t("Test simulator entries detected")}</div>
          <p className="text mt-1">
            {t("AWS SES mailbox simulator addresses (@simulator.amazonses.com) are test addresses and are excluded from live deliverability alerts.")}
          </p>
          <div className="mt-3">
            <Button variant="secondary" size="sm" onClick={() => setConfirmSimCleanup(true)} data-testid="cleanup-simulator-suppressions">
              <Trash2 />{t("Remove simulator entries")} ({formatNumber(simulatorRows.length)})
            </Button>
          </div>
        </div>
      )}
      {total > 0 && (
        <div className="mixes mt-5">
          <Mix title={t("Why they are blocked")} parts={TYPES.map((type) => ({ label: tText(TYPE_META[type].label), value: counts[type], tincture: MIX_TINCTURE[type] }))} />
        </div>
      )}
      {total === 0 ? (
        <Empty
          title={t("No suppressions yet")}
          action={
            <>
              <Button onClick={() => setAdding(true)}>
                <Plus />{t("Add suppression")}
              </Button>{" "}
              <Button variant="secondary" onClick={() => setImporting(true)}>
                <Upload />{t("Import CSV")}
              </Button>
            </>
          }
        >
          {t("herald adds hard bounces itself when a provider proves a recipient is undeliverable. Add manual or imported entries here when you need them.")}
        </Empty>
      ) : rows.length === 0 ? (
        <Empty title={t("No suppressions match")} action={<Button variant="secondary" onClick={() => setParams({}, { replace: true })}>{t("Clear filters")}</Button>}>
          {`${t("Nothing")}${filter ? t(" suppressed as {type}", { type: tText(TYPE_META[filter].label).toLowerCase() }) : ""}${q ? t(" matching “{q}”", { q }) : ""}${t(" in this project.")}`}
        </Empty>
      ) : (
        <section className="section" aria-labelledby="suppressions-heading">
          <div className="section-head">
            <h2 id="suppressions-heading">{t("Blocked recipients")}</h2>
            <span className="meta">
              {tn(rows.length, "{count} shown")}{filter || q ? t(" of {total}", { total: formatNumber(total) }) : ""}
            </span>
          </div>
          <table className="table table-stack table-plain suppressions-table" aria-label={t("Suppressions")} data-testid="suppressions-table">
            <colgroup>
              <col style={{ width: 140 }} />
              <col />
              <col style={{ width: "34%" }} />
              <col style={{ width: 128 }} />
              <col style={{ width: 140 }} />
            </colgroup>
            <thead>
              <tr>
                <th scope="col">{t("Type")}</th>
                <th scope="col">{t("Address or domain")}</th>
                <th scope="col" data-sm="hide">{t("Reason")}</th>
                <th scope="col" className="num" data-sm="hide">{t("Added")}</th>
                <th scope="col" className="num" data-sm="end">
                  <span className="sr-only">{t("Actions")}</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {rows.map((s, i) => (
                <tr key={s.id} aria-selected={i === sel} onMouseEnter={() => setSel(i)} data-testid="suppression-row">
                  <td>
                    <Status status={TYPE_META[s.type].status}>{tText(TYPE_META[s.type].label)}</Status>
                  </td>
                  <td>
                    <div className="two">
                      <span className="flex flex-wrap items-center gap-2">
                        <span className="mono" style={{ overflowWrap: "anywhere", whiteSpace: "normal" }}>{targetOf(s)}</span>
                        {isSimulatorSuppression(s) && <span className="tag" data-testid="simulator-pill">{t("Simulator")}</span>}
                      </span>
                      <span className="s">{s.address ? t("Address") : t("Domain")}</span>
                    </div>
                  </td>
                  <td data-sm="hide">
                    <div className="two">
                      <span>{s.reason}</span>
                      <span className="s">{s.notes ?? t("No notes")}</span>
                    </div>
                  </td>
                  <td className="num subtle" data-sm="hide" title={s.created_at}>
                    {formatRelative(s.created_at)}
                  </td>
                  <td className="num" data-sm="end">
                    <Button variant="ghost" size="sm" className="act-danger" onClick={() => setRemoving(s)} data-testid={`remove-${s.id}`}>
                      <Trash2 />{t("Remove")}
                    </Button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
          <div className="list-foot">
            <span>
              <Ban size={14} /> {t("Suppressions are project-scoped. Exact addresses win over domain entries.")}
              {filtered.hasNextPage && (
                <>
                  {" - "}
                  <button type="button" className="link underline decoration-border-strong underline-offset-3" onClick={() => void filtered.fetchNextPage()} disabled={filtered.isFetchingNextPage} data-testid="load-more">
                    {filtered.isFetchingNextPage ? t("Loading") : t("Load more")}
                  </button>
                </>
              )}
            </span>
            <span className="keys hide-sm">
              <span><Kbd>J</Kbd><Kbd>K</Kbd> {t("Move")}</span>
              <span><Kbd>Enter</Kbd> {t("Remove")}</span>
              <span><Kbd>R</Kbd> {t("Refresh")}</span>
              <span><Kbd>/</Kbd> {t("Search")}</span>
            </span>
          </div>
        </section>
      )}
      <AddSuppressionDialog open={adding} onOpenChange={setAdding} />
      <ImportSuppressionDialog open={importing} onOpenChange={setImporting} existing={allList} />
      <RemoveSuppressionDialog suppression={removing} onClose={() => setRemoving(null)} />
      <Dialog open={confirmSimCleanup} onOpenChange={setConfirmSimCleanup}>
        <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md" data-testid="cleanup-simulator-dialog">
          <DialogHeader>
            <DialogTitle className="text-lg font-semibold">{t("Remove simulator entries?")}</DialogTitle>
            <DialogDescription>
              {t("Only loaded @simulator.amazonses.com test suppressions will be removed. Live bounce and complaint suppressions remain untouched.")}
            </DialogDescription>
          </DialogHeader>
          <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
            <Button variant="secondary" onClick={() => setConfirmSimCleanup(false)}>{t("Cancel")}</Button>
            <Button variant="danger" disabled={cleaningSim || simulatorRows.length === 0} onClick={() => void cleanupSimulators()} data-testid="confirm-cleanup-simulators">
              {cleaningSim ? t("Removing") : t("Remove simulator entries")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}
