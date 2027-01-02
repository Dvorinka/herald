import { Download, Pencil, Plus, Search, Trash2, Upload, Users } from "lucide-react";
import { useEffect, useMemo, useRef, useState, type FormEvent } from "react";
import { Link, useNavigate, useSearchParams } from "react-router";
import { toast } from "sonner";

import { ApiError, type Schemas } from "@/api/client";
import { useContacts, useContactTimeline, useCreateContact, useDeleteContact, useExportContacts, useImportContactsCsv, useUpdateContact } from "@/api/queries/contacts";
import { Arms, Mark, Status } from "@/components/brand/marks";
import { Mix } from "@/components/brand/mix";
import { CurlButton, Empty, ErrorState, Loading, PageHead, TestModeEmpty } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { asProperties, parsePropertiesJson, patchProperties, propertiesOf, columnTitle, contactName, propertyColumns, propertyMix, propertyValueText } from "@/lib/contacts";
import { formatDateTime, formatNumber, formatRelative } from "@/lib/format";
import { t, tn, tText, useLocale } from "@/lib/i18n";
import { useMode } from "@/lib/mode";
import { useProject } from "@/lib/project";
import { statusOf } from "@/lib/status";

type Contact = Schemas["Contact"];

const errorText = (err: unknown) => (err instanceof ApiError ? `${err.message} (${err.code})` : t("The request failed."));
const mailbox = (raw: string) => raw.trim().toLowerCase().replace(/^.*<([^<>]+)>$/, "$1").trim();
const emailValid = (raw: string) => {
  const box = mailbox(raw);
  return box.length <= 320 && /^[^\s@]+@[^\s@]+$/.test(box);
};

const TEXTAREA =
  "w-full min-w-0 rounded-md border border-border-strong bg-bg px-3 py-2 font-mono text-sm text-fg transition-[border-color] duration-[120ms] outline-none placeholder:text-fg-subtle focus-visible:border-fg disabled:cursor-not-allowed disabled:opacity-50";

function ContactFormDialog({
  contact,
  open,
  onOpenChange,
}: {
  /** Null for create; the contact being edited otherwise. */
  contact: Contact | null;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  useLocale();
  const create = useCreateContact();
  const update = useUpdateContact();
  const editing = contact !== null;
  const origin = contact?.id ?? "new";
  const [email, setEmail] = useState(() => contact?.email_address ?? "");
  const [propsText, setPropsText] = useState(() => (contact ? JSON.stringify(propertiesOf(contact), null, 2) : "{}"));
  const [error, setError] = useState<string | null>(null);
  // A different contact (or create) after the last close starts from its own values.
  const [seenOrigin, setSeenOrigin] = useState(origin);
  if (seenOrigin !== origin) {
    setSeenOrigin(origin);
    setEmail(contact?.email_address ?? "");
    setPropsText(contact ? JSON.stringify(propertiesOf(contact), null, 2) : "{}");
    setError(null);
  }

  const parsed = parsePropertiesJson(propsText);
  const patch = editing && parsed.properties ? patchProperties(propertiesOf(contact), parsed.properties) : {};
  const emailChanged = editing && mailbox(email) !== contact.email_address;
  const unchanged = editing && !emailChanged && Object.keys(patch).length === 0;
  const pending = create.isPending || update.isPending;

  const reset = () => {
    setEmail("");
    setPropsText("{}");
    setError(null);
  };
  const close = (next: boolean) => {
    onOpenChange(next);
    if (!next) reset();
  };
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    if (!parsed.properties) {
      setError(parsed.error);
      return;
    }
    try {
      if (!editing) {
        const created = await create.mutateAsync({ email_address: email.trim(), properties: asProperties(parsed.properties) });
        toast.success(t("Contact added"), { description: created.email_address });
      } else {
        const updated = await update.mutateAsync({
          id: contact.id,
          body: {
            ...(emailChanged ? { email_address: email.trim() } : {}),
            ...(Object.keys(patch).length > 0 ? { properties: asProperties(patch) } : {}),
          },
        });
        toast.success(t("Contact updated"), { description: updated.email_address });
      }
      close(false);
    } catch (err) {
      setError(errorText(err));
    }
  };

  return (
    <Dialog open={open} onOpenChange={close}>
      <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-lg" data-testid={editing ? "edit-contact-dialog" : "add-contact-dialog"}>
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{editing ? t("Edit contact") : t("Add contact")}</DialogTitle>
          <DialogDescription>
            {editing
              ? t("Change the address or the properties. Only the keys that differ are sent.")
              : t("One person per project. A second contact with the same address is refused.")}
          </DialogDescription>
        </DialogHeader>
        <form id="contact-form" className="grid gap-4" onSubmit={(e) => void submit(e)}>
          <div className="field">
            <Label htmlFor="contact-email">{t("Email address")}</Label>
            <Input
              id="contact-email"
              required
              type="email"
              value={email}
              onChange={(e) => setEmail(e.target.value)}
              placeholder="customer@example.com"
              data-testid="contact-email"
            />
            {email.trim() !== "" && !emailValid(email) && (
              <p className="text-sm text-gules-text" role="alert">{t("Enter a valid email address.")}</p>
            )}
          </div>
          <div className="field">
            <Label htmlFor="contact-properties">
              {t("Properties")} <span className="text-fg-subtle">{t("JSON, optional")}</span>
            </Label>
            <textarea data-slot="textarea"
              id="contact-properties"
              value={propsText}
              onChange={(e) => setPropsText(e.target.value)}
              placeholder={'{\n  "name": "Jordan Lee",\n  "plan": "pro"\n}'}
              rows={7}
              spellCheck={false}
              className={TEXTAREA}
              data-testid="contact-properties"
            />
            {parsed.error ? (
              <p className="text-sm text-gules-text" role="alert">{parsed.error}</p>
            ) : (
              <p className="field-help">
                {editing
                  ? t("A JSON object. Removing a key here deletes that property; setting it to null does the same.")
                  : t("A JSON object of anything you know about this person: name, plan, customer id. Keys become table columns.")}
              </p>
            )}
          </div>
          {error && <p className="text-sm text-gules-text" role="alert">{error}</p>}
        </form>
        <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
          <Button variant="secondary" onClick={() => close(false)}>{t("Cancel")}</Button>
          <Button
            type="submit"
            form="contact-form"
            disabled={pending || !emailValid(email) || parsed.error !== null || unchanged}
            data-testid={editing ? "save-contact-submit" : "create-contact-submit"}
          >
            {pending ? t("Saving") : editing ? t("Save changes") : t("Add contact")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

type TimelineItem = Schemas["TimelineItem"];

const EVENT_LABEL = new Map<string, string>([
  ["contact.created", "Contact created"],
  ["contact.updated", "Contact updated"],
  ["contact.deleted", "Contact deleted"],
  ["contact.subscribed", "Subscribed"],
  ["contact.unsubscribed", "Unsubscribed"],
]);
const EVENT_MARK = new Map<string, string>([
  ["contact.created", "found"],
  ["contact.updated", "sent"],
  ["contact.deleted", "disabled"],
  ["contact.subscribed", "enabled"],
  ["contact.unsubscribed", "disabled"],
]);

export interface ContactTimelineRow {
  summary: string;
  meta: string;
  mark: string;
  detail: string | null;
}

/** One unified-timeline item as its row reads: events by label and type, emails by subject, status and sender. */
export function contactTimelineRow(item: TimelineItem): ContactTimelineRow {
  if (item.kind === "email") {
    const status = item.status ?? "";
    return {
      summary: item.subject?.trim() ? item.subject : "(no subject)",
      meta: statusOf(status).label || status,
      mark: status || "none",
      detail: item.sender?.trim() ? item.sender : null,
    };
  }
  const type = item.type ?? "";
  return {
    summary: tText(EVENT_LABEL.get(type) ?? (type || t("Event"))),
    meta: type,
    mark: EVENT_MARK.get(type) ?? "none",
    detail: null,
  };
}

/** The contact's unified timeline (its own events plus the emails sent to it), newest first as the API returns it. */
function ContactTimeline({ contact }: { contact: Contact }) {
  useLocale();
  const project = useProject();
  const timeline = useContactTimeline(contact.id);
  if (timeline.isPending) return <p className="text-sm text-fg-muted" role="status">{t("Loading the timeline")}</p>;
  if (timeline.isError) return <ErrorState error={timeline.error} retry={() => void timeline.refetch()} />;
  const list = timeline.data?.pages.flatMap((p) => p.data) ?? [];
  if (list.length === 0) return <p className="text-sm text-fg-muted">{t("No events or emails recorded for this contact yet.")}</p>;
  return (
    <>
      <ol className="timeline" data-testid="contact-timeline">
        {list.map((item) => {
          const row = contactTimelineRow(item);
          return (
            <li key={`${item.kind}:${item.id}`} className="ev">
              <div className="rail"><Mark status={row.mark} /></div>
              <div className="min-w-0">
                <div className="head">
                  {item.kind === "email" ? (
                    <Link className="summary link" to={`/p/${project}/emails/${item.id}`} data-testid="contact-timeline-email">{row.summary}</Link>
                  ) : (
                    <span className="summary">{row.summary}</span>
                  )}
                  {row.meta && <span className="type">{row.meta}</span>}
                </div>
                {row.detail && <div className="detail mono" title={row.detail}>{row.detail}</div>}
              </div>
              <div className="when" title={formatDateTime(item.occurred_at)}>{formatRelative(item.occurred_at)}</div>
            </li>
          );
        })}
      </ol>
      {timeline.hasNextPage && (
        <p className="mt-1">
          <button
            type="button"
            className="link underline decoration-border-strong underline-offset-3"
            onClick={() => void timeline.fetchNextPage()}
            disabled={timeline.isFetchingNextPage}
            data-testid="load-more-contact-timeline"
          >
            {timeline.isFetchingNextPage ? t("Loading") : t("Load more")}
          </button>
        </p>
      )}
    </>
  );
}

/** Whether broadcasts may reach this person at all, and the switch for it. */
function OptOut({ contact }: { contact: Contact }) {
  const update = useUpdateContact();
  const [out, setOut] = useState(contact.unsubscribed ?? false);
  const flip = async () => {
    try {
      const saved = await update.mutateAsync({ id: contact.id, body: { unsubscribed: !out } });
      setOut(saved.unsubscribed ?? !out);
      toast.success(out ? t("Contact can receive broadcasts again") : t("Contact unsubscribed from all broadcasts"));
    } catch (err) {
      toast.error(errorText(err));
    }
  };
  return (
    <section className="consent" data-out={out || undefined} data-testid="contact-consent">
      <div>
        <b><Status status={out ? "suppressed" : "enabled"}>{out ? t("Unsubscribed from all broadcasts") : t("Can receive broadcasts")}</Status></b>
        <p>{out ? t("Resubscribe only when the person asked you to.") : t("Topics and suppressions still apply.")}</p>
      </div>
      <Button variant="secondary" size="sm" disabled={update.isPending} onClick={() => void flip()} data-testid="contact-opt-out">{out ? t("Resubscribe") : t("Unsubscribe")}</Button>
    </section>
  );
}

function ContactDetailDialog({
  contact,
  onClose,
  onEdit,
  onDelete,
}: {
  contact: Contact | null;
  onClose: () => void;
  onEdit: (c: Contact) => void;
  onDelete: (c: Contact) => void;
}) {
  useLocale();
  const props = contact ? propertiesOf(contact) : {};
  const keys = Object.keys(props).toSorted();
  return (
    <Dialog open={contact !== null} onOpenChange={(open) => { if (!open) onClose(); }}>
      <DialogContent className="max-h-[calc(100vh-2rem)] gap-5 overflow-y-auto rounded-[20px] p-6 sm:max-w-xl" data-testid="contact-detail-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold break-anywhere">{contact?.email_address ?? t("Contact")}</DialogTitle>
          <DialogDescription>
            {contact ? (
              <>{t("Contact")} <span className="mono">{contact.id}</span>{t(" · added {added} · updated {updated}", { added: formatRelative(contact.created_at), updated: formatRelative(contact.updated_at) })}</>
            ) : (
              ""
            )}
          </DialogDescription>
        </DialogHeader>
        <div className="grid gap-6">
          <section aria-labelledby="contact-properties-heading">
            <h3 id="contact-properties-heading" className="mb-2 text-md font-semibold">{t("Properties")}</h3>
            {keys.length === 0 ? (
              <p className="text-sm text-fg-muted">{t("No properties on this contact.")}</p>
            ) : (
              <dl className="dl">
                {keys.map((key) => (
                  <div key={key} className="contents">
                    <dt>{key}</dt>
                    <dd>
                      <span className="trunc" title={propertyValueText(props[key])}>{propertyValueText(props[key])}</span>
                    </dd>
                  </div>
                ))}
              </dl>
            )}
          </section>
          {contact && <OptOut contact={contact} />}
          <section aria-labelledby="contact-timeline-heading">
            <h3 id="contact-timeline-heading" className="mb-3 text-md font-semibold">{t("Timeline")}</h3>
            <p className="mb-3 text-sm text-fg-muted">{t("Events and emails for this contact, newest first.")}</p>
            {contact && <ContactTimeline contact={contact} />}
          </section>
        </div>
        <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
          <Button variant="secondary" onClick={onClose}>{t("Close")}</Button>
          <Button variant="danger" onClick={() => contact && onDelete(contact)} disabled={!contact} data-testid="detail-delete-contact">
            <Trash2 />{t("Delete")}
          </Button>
          <Button onClick={() => contact && onEdit(contact)} disabled={!contact} data-testid="detail-edit-contact">
            <Pencil />{t("Edit contact")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function DeleteContactDialog({ contact, onClose }: { contact: Contact | null; onClose: () => void }) {
  useLocale();
  const remove = useDeleteContact();
  const [error, setError] = useState<string | null>(null);
  const close = () => {
    setError(null);
    onClose();
  };
  const submit = async () => {
    if (!contact) return;
    setError(null);
    try {
      await remove.mutateAsync(contact.id);
      toast.success(t("Contact deleted"), { description: contact.email_address });
      close();
    } catch (err) {
      setError(errorText(err));
    }
  };
  return (
    <Dialog open={contact !== null} onOpenChange={(open) => { if (!open) close(); }}>
      <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md" data-testid="delete-contact-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{t("Delete {email}", { email: contact?.email_address ?? t("contact") })}</DialogTitle>
          <DialogDescription>{t("The contact and its properties leave this project. Its events stay in the log.")}</DialogDescription>
        </DialogHeader>
        {error && <p className="text-sm text-gules-text" role="alert">{error}</p>}
        <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
          <Button variant="secondary" onClick={close}>{t("Cancel")}</Button>
          <Button variant="danger" onClick={() => void submit()} disabled={remove.isPending} data-testid="confirm-delete-contact">
            {remove.isPending ? t("Deleting") : t("Delete contact")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function ImportContactsDialog({ open, onOpenChange }: { open: boolean; onOpenChange: (open: boolean) => void }) {
  useLocale();
  const importContacts = useImportContactsCsv();
  const [text, setText] = useState("");
  const [result, setResult] = useState<Schemas["ContactImportResult"] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const file = useRef<HTMLInputElement>(null);

  const reset = () => {
    setText("");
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
      setResult(await importContacts.mutateAsync(text));
    } catch (err) {
      setError(errorText(err));
    }
  };

  return (
    <Dialog open={open} onOpenChange={close}>
      <DialogContent className="max-h-[calc(100vh-2rem)] gap-5 overflow-y-auto rounded-[20px] p-6 sm:max-w-xl" data-testid="import-contacts-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{t("Import CSV")}</DialogTitle>
          <DialogDescription>
            {t("The header row must contain an email_address column; every other column becomes a property on that row. Up to 1000 contacts at a time. Addresses already in this project are counted as existing and left unchanged.")}
          </DialogDescription>
        </DialogHeader>
        <div className="grid gap-4">
          <div className="field">
            <Label htmlFor="import-contacts-csv">{t("CSV")}</Label>
            <textarea data-slot="textarea"
              id="import-contacts-csv"
              value={text}
              onChange={(e) => edit(e.target.value)}
              placeholder={"email_address,name,plan\ncustomer@example.com,Jordan Lee,pro"}
              rows={7}
              spellCheck={false}
              className={TEXTAREA}
              data-testid="import-contacts-csv"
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
                data-testid="import-contacts-file"
                onChange={async (e) => {
                  const f = e.target.files?.[0];
                  if (f) edit(await f.text());
                  e.target.value = "";
                }}
              />
              <p className="field-help">{t("The file stays in this browser; only the rows below are sent.")}</p>
            </div>
          </div>
          {result && (
            <div data-testid="import-contacts-result" role="status">
              <p className="text-sm">
                {t("Import finished:")} <b>{formatNumber(result.created)}</b> {t("created,")} <b>{formatNumber(result.existing)}</b> {t("already contacts,")}{" "}
                <b>{formatNumber(result.invalid.length)}</b> {t("invalid.")}
              </p>
              {result.invalid.slice(0, 5).map((inv) => (
                <p key={inv.index} className="text-sm text-fg-muted">
                  {t("Row {line}: {message}", { line: inv.index + 1, message: inv.message })}
                </p>
              ))}
              {result.invalid.length > 5 && <p className="text-sm text-fg-muted">{tn(result.invalid.length - 5, "And {count} more invalid row.")}</p>}
            </div>
          )}
          {error && <p className="text-sm text-gules-text" role="alert">{error}</p>}
        </div>
        <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
          <Button variant="secondary" onClick={() => close(false)} data-testid="close-import-contacts">{t("Close")}</Button>
          <Button onClick={() => void submit()} disabled={importContacts.isPending || text.trim() === ""} data-testid="import-contacts-submit">
            {importContacts.isPending ? t("Importing") : t("Import contacts")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export default function Contacts() {
  useLocale();
  const project = useProject();
  const mode = useMode();
  const navigate = useNavigate();
  const [params, setParams] = useSearchParams();
  const q = params.get("q") ?? "";
  const [draft, setDraft] = useState(q);
  const search = useRef<HTMLInputElement>(null);
  const [seenQ, setSeenQ] = useState(q);
  if (seenQ !== q) {
    setSeenQ(q);
    setDraft(q);
  }

  const contacts = useContacts(q);
  const exportContacts = useExportContacts();
  // SAFETY: the list query only ever returns the JSON page shape; the csv shape is requested separately for export.
  const rows = useMemo(() => contacts.data?.pages.flatMap((p) => (p as Schemas["ContactList"]).data) ?? [], [contacts.data]);
  const columns = useMemo(() => propertyColumns(rows), [rows]);

  const [adding, setAdding] = useState(false);
  const [importing, setImporting] = useState(false);
  const [editing, setEditing] = useState<Contact | null>(null);
  const [detail, setDetail] = useState<Contact | null>(null);
  const [deleting, setDeleting] = useState<Contact | null>(null);
  const [sel, setSel] = useState(0);
  if (rows.length > 0 && sel >= rows.length) setSel(rows.length - 1);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.metaKey || e.ctrlKey || e.altKey) return;
      if (e.target instanceof HTMLElement && (e.target.isContentEditable || e.target.closest("input, textarea, select, [role='dialog'], [role='listbox'], [role='menu']"))) return;
      if (e.key === "/") {
        e.preventDefault();
        search.current?.focus();
      } else if (e.key === "j") setSel((i) => Math.min(Math.max(0, rows.length - 1), i + 1));
      else if (e.key === "k") setSel((i) => Math.max(0, i - 1));
      else if (e.key === "Enter" && rows[sel] && !(e.target instanceof HTMLButtonElement || e.target instanceof HTMLAnchorElement)) {
        setDetail(rows[sel]);
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [rows, sel]);

  const setParam = (key: string, value: string) => {
    const next = new URLSearchParams(params);
    if (value) next.set(key, value);
    else next.delete(key);
    setParams(next, { replace: true });
  };

  const exportCsv = async () => {
    try {
      const csv = await exportContacts.mutateAsync(q);
      const blob = new Blob([csv], { type: "text/csv" });
      const url = URL.createObjectURL(blob);
      const a = document.createElement("a");
      a.href = url;
      a.download = "contacts.csv";
      a.click();
      URL.revokeObjectURL(url);
      toast.success(t("Contacts exported"), { description: "contacts.csv" });
    } catch (err) {
      toast.error(t("Export failed"), { description: errorText(err) });
    }
  };

  if (mode === "test") {
    return (
      <>
        <PageHead title={t("Contacts")} sub={t("Your audience: one person per project, with the properties you know about them.")} />
        <TestModeEmpty channel={t("contacts")} onSwitchLive={() => void navigate(`/p/${project}/contacts`)} />
      </>
    );
  }

  if (contacts.isError) return <ErrorState error={contacts.error} retry={() => void contacts.refetch()} />;

  return (
    <>
      <PageHead
        title={t("Contacts")}
        sub={t("Your audience: one person per project, with the properties you know about them.")}
        actions={
          <>
            <CurlButton path={`/v1/contacts${q ? `?q=${encodeURIComponent(q)}` : ""}`} />
            <Button
              variant="secondary"
              onClick={() => void exportCsv()}
              disabled={rows.length === 0 || exportContacts.isPending}
              data-testid="export-contacts"
            >
              <Download />{t("Export")}
            </Button>
            <Button variant="secondary" onClick={() => setImporting(true)} data-testid="open-import-contacts">
              <Upload />{t("Import CSV")}
            </Button>
            <Button onClick={() => setAdding(true)} data-testid="open-add-contact">
              <Plus />{t("Add contact")}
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
            placeholder={t("Search by email address")}
            aria-label={t("Search contacts")}
            className="h-full min-w-0 flex-1 bg-transparent outline-none placeholder:text-fg-subtle"
            data-testid="contact-search"
          />
        </form>
      </div>
      {!contacts.data ? (
        <Loading rows={4} />
      ) : rows.length === 0 ? (
        q ? (
          <Empty title={t("No contacts match")} action={<Button variant="secondary" onClick={() => setParams({}, { replace: true })}>{t("Clear filters")}</Button>}>
            {t("Nothing matching \u201c{q}\u201d in this project.", { q })}
          </Empty>
        ) : (
          <Empty
            title={t("No contacts yet")}
            action={
              <>
                <Button onClick={() => setAdding(true)}><Plus />{t("Add contact")}</Button>{" "}
                <Button variant="secondary" onClick={() => setImporting(true)}><Upload />{t("Import CSV")}</Button>
              </>
            }
          >
            {t("Contacts show up here when you add them or import a CSV with an email_address column.")}
          </Empty>
        )
      ) : (
        <section className="section" aria-labelledby="contacts-heading">
          <div className="section-head">
            <h2 id="contacts-heading">{t("Audience")}</h2>
            <span className="meta">{tn(rows.length, "{count} shown")}{q ? t(" matching") : ""}</span>
          </div>
          {columns.length > 0 && (
            <div className="mixes">
              {columns.slice(0, 3).map((key) => <Mix key={key} title={columnTitle(key)} parts={propertyMix(rows, key)} />)}
            </div>
          )}
          <div style={{ opacity: contacts.isPlaceholderData ? 0.6 : 1 }}>
            <table className="table table-stack contacts" aria-label={t("Contacts")} data-testid="contacts-table">
              <colgroup>
                <col />
                {columns.map((key) => (
                  <col key={key} style={{ width: 130 }} />
                ))}
                <col style={{ width: 110 }} />
                <col style={{ width: 100 }} />
              </colgroup>
              <thead>
                <tr>
                  <th scope="col">{t("Contact")}</th>
                  {columns.map((key) => (
                    <th scope="col" key={key} data-sm="hide" title={key}>{columnTitle(key)}</th>
                  ))}
                  <th scope="col" className="num" data-sm="hide">{t("Added")}</th>
                  <th scope="col" className="num" data-sm="end">
                    <span className="sr-only">{t("Actions")}</span>
                  </th>
                </tr>
              </thead>
              <tbody>
                {rows.map((c, i) => {
                  const props = propertiesOf(c);
                  return (
                    <tr
                      key={c.id}
                      data-testid="contact-row"
                      aria-selected={i === sel}
                      onClick={() => setDetail(c)}
                      onMouseEnter={() => setSel(i)}
                    >
                      <td>
                        <div className="who">
                          <Arms name={c.email_address} />
                          <div className="two">
                            <span>{contactName(c) || c.email_address}</span>
                            <span className="s flex items-center gap-2" title={c.id}>{contactName(c) !== "" && <span className="truncate">{c.email_address}</span>}{c.unsubscribed ? <Status status="suppressed">{t("Unsubscribed")}</Status> : contactName(c) === "" ? <span className="mono">{c.id}</span> : null}</span>
                          </div>
                        </div>
                      </td>
                      {columns.map((key) => (
                        <td key={key} data-sm="hide">
                          {propertyValueText(props[key]) !== "" ? (
                            <span className="val" title={propertyValueText(props[key])}>{propertyValueText(props[key])}</span>
                          ) : (
                            <span className="subtle">-</span>
                          )}
                        </td>
                      ))}
                      <td className="num subtle" data-sm="hide" title={formatDateTime(c.created_at)}>
                        {formatRelative(c.created_at)}
                      </td>
                      <td className="num" data-sm="end">
                        <span className="row-acts">
                          <Button
                            variant="ghost"
                            size="icon-sm"
                            aria-label={t("Edit")}
                            title={t("Edit")}
                            onClick={(e) => {
                              e.stopPropagation();
                              setEditing(c);
                            }}
                            data-testid={`edit-${c.id}`}
                          >
                            <Pencil />
                          </Button>
                          <Button
                            variant="ghost"
                            size="icon-sm"
                            className="act-danger"
                            aria-label={t("Delete")}
                            title={t("Delete")}
                            onClick={(e) => {
                              e.stopPropagation();
                              setDeleting(c);
                            }}
                            data-testid={`delete-${c.id}`}
                          >
                            <Trash2 />
                          </Button>
                        </span>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
          <div className="list-foot">
            <span className="inline-flex items-center gap-2">
              <Users size={14} /> {tn(rows.length, "{count} shown")}
              {contacts.hasNextPage && (
                <>
                  {" - "}
                  <button type="button" className="link underline decoration-border-strong underline-offset-3" onClick={() => void contacts.fetchNextPage()} disabled={contacts.isFetchingNextPage} data-testid="load-more-contacts">
                    {contacts.isFetchingNextPage ? t("Loading") : t("Load more")}
                  </button>
                </>
              )}
            </span>
            <span className="keys hide-sm">
              <span><kbd className="kbd">J</kbd><kbd className="kbd">K</kbd> {t("Move")}</span>
              <span><kbd className="kbd">Enter</kbd> {t("Open")}</span>
            </span>
          </div>
        </section>
      )}
      <ContactFormDialog contact={null} open={adding} onOpenChange={setAdding} />
      <ContactFormDialog
        contact={editing}
        open={editing !== null}
        onOpenChange={(open) => { if (!open) setEditing(null); }}
      />
      <ContactDetailDialog
        contact={detail ? (rows.find((r) => r.id === detail.id) ?? detail) : null}
        onClose={() => setDetail(null)}
        onEdit={(c) => { setDetail(null); setEditing(c); }}
        onDelete={(c) => { setDetail(null); setDeleting(c); }}
      />
      <DeleteContactDialog contact={deleting} onClose={() => setDeleting(null)} />
      <ImportContactsDialog open={importing} onOpenChange={setImporting} />
    </>
  );
}
