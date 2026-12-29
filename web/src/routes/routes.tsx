import { Select } from "@/components/ui/select";
import { Archive, ChevronDown, ChevronUp, CircleSlash, Forward, Mail, Pencil, Plus, Trash2, Webhook } from "lucide-react";
import { useState, type FormEvent, type ReactNode } from "react";
import { useSearchParams } from "react-router";
import { toast } from "sonner";

import { ApiError, type Schemas } from "@/api/client";
import { useCreateInboundRoute, useDeleteInboundRoute, useInboundRoutes, useTestInboundRoute, useUpdateInboundRoute } from "@/api/queries/providers";
import { useWebhookEndpoints } from "@/api/queries/webhooks";
import { Mark } from "@/components/brand/marks";
import { CurlButton, Empty, ErrorState, Loading, PageHead, Seg, errorText } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { t, tn, useLocale } from "@/lib/i18n";

type Route = Schemas["InboundRoute"];
type Action = Schemas["InboundRouteAction"];
type Endpoint = Schemas["WebhookEndpoint"];

export interface RouteForm {
  name: string;
  enabled: boolean;
  recipient: string;
  sender: string;
  senderDomain: string;
  subjectContains: string;
  headerName: string;
  headerValue: string;
  action: Action;
  endpointId: string;
  forwardTo: string;
}

export const emptyRouteForm: RouteForm = {
  name: "", enabled: true, recipient: "", sender: "", senderDomain: "",
  subjectContains: "", headerName: "", headerValue: "", action: "store", endpointId: "", forwardTo: "",
};

/** The form's conditions: trimmed, blank fields omitted (blank means unset, and an empty object matches every message). */
export function conditionsFromForm(f: RouteForm): Schemas["InboundRouteConditions"] {
  const out: Schemas["InboundRouteConditions"] = {};
  if (f.recipient.trim() !== "") out.recipient = f.recipient.trim();
  if (f.sender.trim() !== "") out.sender = f.sender.trim();
  if (f.senderDomain.trim() !== "") out.sender_domain = f.senderDomain.trim();
  if (f.subjectContains.trim() !== "") out.subject_contains = f.subjectContains.trim();
  if (f.headerName.trim() !== "") {
    out.header = f.headerValue.trim() !== ""
      ? { name: f.headerName.trim(), value_contains: f.headerValue.trim() }
      : { name: f.headerName.trim() };
  }
  return out;
}

function sameConditions(a: Schemas["InboundRouteConditions"], b: Schemas["InboundRouteConditions"]): boolean {
  return a.recipient === b.recipient && a.sender === b.sender && a.sender_domain === b.sender_domain
    && a.subject_contains === b.subject_contains
    && (a.header?.name ?? "") === (b.header?.name ?? "")
    && (a.header?.value_contains ?? "") === (b.header?.value_contains ?? "");
}

/** Create payload: every condition travels (an empty object is the catch-all); webhook carries endpoint_id, forward carries forward_to. */
export function createRouteBody(f: RouteForm): Schemas["CreateInboundRouteRequest"] {
  return {
    name: f.name.trim(),
    enabled: f.enabled,
    conditions: conditionsFromForm(f),
    action: f.action,
    ...(f.action === "webhook"
      ? { action_config: { endpoint_id: f.endpointId } }
      : f.action === "forward"
        ? { action_config: { forward_to: f.forwardTo.trim() } }
        : {}),
  };
}

/**
 * Partial update payload: only changed fields. Conditions travel as a whole
 * replacement when they differ, so clearing a field clears it on the server.
 * When the action or its target changes, both `action` and `action_config`
 * travel together so switching away clears the old config.
 */
export function updateRouteBody(r: Route, f: RouteForm): Schemas["UpdateInboundRouteRequest"] {
  const out: Schemas["UpdateInboundRouteRequest"] = {};
  if (f.name.trim() !== "" && f.name.trim() !== r.name) out.name = f.name.trim();
  if (f.enabled !== r.enabled) out.enabled = f.enabled;
  const cond = conditionsFromForm(f);
  if (!sameConditions(cond, r.conditions)) out.conditions = cond;
  const endpointId = f.action === "webhook" ? f.endpointId : "";
  const forwardTo = f.action === "forward" ? f.forwardTo.trim() : "";
  const cfg = r.action_config;
  if (f.action !== r.action || endpointId !== (cfg.endpoint_id ?? "") || forwardTo !== (cfg.forward_to ?? "")) {
    out.action = f.action;
    out.action_config =
      f.action === "webhook"
        ? { endpoint_id: f.endpointId }
        : f.action === "forward"
          ? { forward_to: f.forwardTo.trim() }
          : {};
  }
  return out;
}

export function formFromRoute(r: Route): RouteForm {
  const cfg = r.action_config;
  return {
    ...emptyRouteForm,
    name: r.name,
    enabled: r.enabled,
    recipient: r.conditions.recipient ?? "",
    sender: r.conditions.sender ?? "",
    senderDomain: r.conditions.sender_domain ?? "",
    subjectContains: r.conditions.subject_contains ?? "",
    headerName: r.conditions.header?.name ?? "",
    headerValue: r.conditions.header?.value_contains ?? "",
    action: r.action,
    endpointId: cfg.endpoint_id ?? "",
    forwardTo: cfg.forward_to ?? "",
  };
}

/**
 * The two position PATCHes that swap the rule at `index` with its neighbour
 * in `dir` (−1 up, +1 down). Positions are not unique in the API (ties break
 * by created_at, then id), so equal positions step apart by one instead of
 * swapping; either way the two PATCHes land in the intended order.
 */
export function swapAssignments(rules: Route[], index: number, dir: -1 | 1): { id: string; position: number }[] {
  const a = rules[index];
  const b = rules[index + dir];
  if (!a || !b) return [];
  if (a.position === b.position) {
    return [
      { id: a.id, position: b.position + dir },
      { id: b.id, position: b.position - dir },
    ];
  }
  return [
    { id: a.id, position: b.position },
    { id: b.id, position: a.position },
  ];
}

/** One-line match summary for the list; an empty condition set matches everything. */
export function conditionsSummary(c: Schemas["InboundRouteConditions"]): string {
  const parts: string[] = [];
  if (c.recipient) parts.push(t("to {value}", { value: c.recipient }));
  if (c.sender) parts.push(t("from {value}", { value: c.sender }));
  if (c.sender_domain) parts.push(t("from @{domain}", { domain: c.sender_domain }));
  if (c.subject_contains) parts.push(t("subject contains “{subject}”", { subject: c.subject_contains }));
  if (c.header) parts.push(c.header.value_contains ? t("header {name}: “{value}”", { name: c.header.name, value: c.header.value_contains }) : t("has header {name}", { name: c.header.name }));
  return parts.length > 0 ? parts.join(" · ") : t("Matches every message");
}

export interface RouteTestForm {
  recipient: string;
  from: string;
  subject: string;
  headerName: string;
  headerValue: string;
}

export const emptyRouteTestForm: RouteTestForm = { recipient: "", from: "", subject: "", headerName: "", headerValue: "" };

/** Sample payload for the test endpoint: trimmed, blank optional fields omitted, one header pair when a name is given. */
export function testSampleBody(f: RouteTestForm): Schemas["TestInboundRouteRequest"] {
  return {
    recipients: f.recipient.trim() !== "" ? [f.recipient.trim()] : [],
    ...(f.from.trim() !== "" ? { from: f.from.trim() } : {}),
    ...(f.subject.trim() !== "" ? { subject: f.subject.trim() } : {}),
    ...(f.headerName.trim() !== "" ? { headers: [{ name: f.headerName.trim(), value: f.headerValue.trim() }] } : {}),
  };
}

const testActionLabel = (a: Schemas["InboundRouteAction"]): string =>
  a === "webhook" ? t("Webhook") : a === "store" ? t("Store only") : a === "drop" ? t("Drop") : t("Forward");

type TestResult = Schemas["TestInboundRouteResult"] | null;

function RouteTestPanel({ result, setResult }: { result: TestResult; setResult: (r: TestResult) => void }) {
  useLocale();
  const test = useTestInboundRoute();
  const [form, setForm] = useState<RouteTestForm>(emptyRouteTestForm);
  const [error, setError] = useState<string | null>(null);
  const set = (patch: Partial<RouteTestForm>) => setForm((f) => ({ ...f, ...patch }));

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    try {
      setResult(await test.mutateAsync(testSampleBody(form)));
    } catch (err) {
      setResult(null);
      setError(errorText(err));
    }
  };

  const winner = result?.matched_rule_id ? result.evaluated.find((e) => e.rule_id === result.matched_rule_id) : undefined;

  return (
    <section className="section bench-side" aria-labelledby="route-test-heading">
      <div className="section-head">
        <h2 id="route-test-heading">{t("Test a sample message")}</h2>
        <span className="meta">{t("Nothing is stored")}</span>
      </div>
      <form className="grid gap-3" onSubmit={(e) => void submit(e)}>
        <div className="grid gap-3">
          <Field id="route-test-recipient" label={t("Recipient")}>
            <Input id="route-test-recipient" type="email" required maxLength={320} value={form.recipient} onChange={(e) => set({ recipient: e.target.value })} placeholder="billing@in.example.com" data-testid="route-test-recipient" />
          </Field>
          <Field id="route-test-from" label={t("From (optional)")}>
            <Input id="route-test-from" type="email" maxLength={1000} value={form.from} onChange={(e) => set({ from: e.target.value })} placeholder="alerts@bank.example" data-testid="route-test-from" />
          </Field>
        </div>
        <Field id="route-test-subject" label={t("Subject (optional)")}>
          <Input id="route-test-subject" maxLength={1000} value={form.subject} onChange={(e) => set({ subject: e.target.value })} placeholder="Your invoice is ready" data-testid="route-test-subject" />
        </Field>
        <div className="grid gap-3">
          <Field id="route-test-header-name" label={t("Header name (optional)")}>
            <Input id="route-test-header-name" maxLength={200} value={form.headerName} onChange={(e) => set({ headerName: e.target.value })} placeholder="X-Route" data-testid="route-test-header-name" />
          </Field>
          <Field id="route-test-header-value" label={t("Header value (optional)")}>
            <Input id="route-test-header-value" maxLength={1000} value={form.headerValue} onChange={(e) => set({ headerValue: e.target.value })} placeholder="ops" data-testid="route-test-header-value" />
          </Field>
        </div>
        {error && <p className="text-sm text-gules-text" role="alert">{error}</p>}
        <div>
          <Button type="submit" disabled={test.isPending || form.recipient.trim() === ""} data-testid="route-test-submit">
            {test.isPending ? t("Testing") : t("Test sample")}
          </Button>
        </div>
      </form>
      {result && (
        <div className="mt-4 grid gap-2" data-testid="route-test-result" aria-live="polite">
          {result.matched_rule_id && result.action ? (
            <p>
              {t("Matches")} <strong>{winner?.name ?? result.matched_rule_id}</strong>{t(" - {action}.", { action: testActionLabel(result.action) })}
            </p>
          ) : (
            <p>{t("No rule matches - default handling (fan-out to all webhook endpoints).")}</p>
          )}
        </div>
      )}
    </section>
  );
}

const endpointLabel = (e: Endpoint): string => (e.description !== "" ? e.description : e.url);

/** One-line action summary; the endpoint's name when the rule posts to one. */
export function actionSummary(r: Route, endpoints: Endpoint[]): string {
  if (r.action === "store") return t("Store only");
  if (r.action === "drop") return t("Drop, no event");
  if (r.action === "forward") {
    const to = r.action_config.forward_to ?? "";
    return t("Forward -> {to}", { to });
  }
  const id = r.action_config.endpoint_id ?? "";
  const ep = endpoints.find((e) => e.id === id);
  return ep ? t("Webhook → {label}", { label: endpointLabel(ep) }) : t("Webhook → {label}", { label: id });
}

const selectClass = "h-10 w-full rounded-md border border-border-strong bg-bg px-3 text-md text-fg outline-none focus-visible:border-fg disabled:opacity-50";

function Field({ id, label, help, children }: { id: string; label: string; help?: string; children: ReactNode }) {
  return (
    <div className="field">
      <Label htmlFor={id}>{label}</Label>
      {children}
      {help && <p className="field-help">{help}</p>}
    </div>
  );
}

function RouteDialog({ route, initialRecipient, endpoints, open, onClose }: { route: Route | null; initialRecipient?: string; endpoints: Endpoint[]; open: boolean; onClose: () => void }) {
  useLocale();
  const create = useCreateInboundRoute();
  const update = useUpdateInboundRoute();
  const editing = route !== null;
  const [form, setForm] = useState<RouteForm>(() => (route ? formFromRoute(route) : { ...emptyRouteForm, recipient: initialRecipient ?? "" }));
  const [error, setError] = useState<string | null>(null);
  const set = (patch: Partial<RouteForm>) => setForm((f) => ({ ...f, ...patch }));
  const pending = create.isPending || update.isPending;

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    try {
      if (route) {
        const body = updateRouteBody(route, form);
        if (Object.keys(body).length === 0) {
          toast(t("No changes to save"));
          onClose();
          return;
        }
        const saved = await update.mutateAsync({ id: route.id, body });
        toast.success(t("Route updated"), { description: saved.name });
      } else {
        const saved = await create.mutateAsync(createRouteBody(form));
        toast.success(t("Route created"), { description: saved.name });
      }
      onClose();
    } catch (err) {
      setError(errorText(err));
    }
  };

  const canSubmit = !pending && form.name.trim() !== "" && (form.action !== "webhook" || form.endpointId !== "") && (form.action !== "forward" || form.forwardTo.trim() !== "");

  return (
    <Dialog open={open} onOpenChange={(o) => { if (!o) onClose(); }}>
      <DialogContent className="max-h-[85vh] overflow-y-auto gap-5 rounded-[20px] p-6 sm:max-w-lg" data-testid="route-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{editing ? t("Edit {name}", { name: route?.name ?? "" }) : t("Add a route")}</DialogTitle>
          <DialogDescription>
            {t("The first enabled rule that matches a message decides what happens to it. All filled conditions must match; leave them blank to match on the rest. An empty set matches every message.")}
          </DialogDescription>
        </DialogHeader>
        <form id="route-form" className="grid gap-4" onSubmit={(e) => void submit(e)}>
          <Field id="route-name" label={t("Name")}>
            <Input id="route-name" required maxLength={120} value={form.name} onChange={(e) => set({ name: e.target.value })} placeholder="Billing mailbox to ops webhook" data-testid="route-name" />
          </Field>
          <div className="field">
            <span className="field-label">{t("State")}</span>
            <Seg label={t("Route state")} value={form.enabled ? "on" : "off"} onChange={(v) => set({ enabled: v === "on" })} options={[{ value: "on", label: t("Enabled") }, { value: "off", label: t("Disabled") }]} />
          </div>
          <fieldset className="grid gap-4">
            <legend className="field-label">{t("Conditions (optional)")}</legend>
            <div className="grid grid-cols-2 gap-4">
              <Field id="route-recipient" label={t("Recipient")}>
                <Input id="route-recipient" type="email" maxLength={320} value={form.recipient} onChange={(e) => set({ recipient: e.target.value })} placeholder="billing@in.example.com" data-testid="route-recipient" />
              </Field>
              <Field id="route-sender" label={t("Sender")}>
                <Input id="route-sender" type="email" maxLength={320} value={form.sender} onChange={(e) => set({ sender: e.target.value })} placeholder="alerts@bank.example" data-testid="route-sender" />
              </Field>
            </div>
            <div className="grid grid-cols-2 gap-4">
              <Field id="route-sender-domain" label={t("Sender domain")}>
                <Input id="route-sender-domain" maxLength={253} value={form.senderDomain} onChange={(e) => set({ senderDomain: e.target.value })} placeholder="example.com" data-testid="route-sender-domain" />
              </Field>
              <Field id="route-subject" label={t("Subject contains")}>
                <Input id="route-subject" maxLength={200} value={form.subjectContains} onChange={(e) => set({ subjectContains: e.target.value })} placeholder="invoice" data-testid="route-subject" />
              </Field>
            </div>
            <div className="grid grid-cols-2 gap-4">
              <Field id="route-header-name" label={t("Header name")}>
                <Input id="route-header-name" maxLength={200} value={form.headerName} onChange={(e) => set({ headerName: e.target.value })} placeholder="X-Route" data-testid="route-header-name" />
              </Field>
              <Field id="route-header-value" label={t("Header value contains (optional)")} help={form.headerName.trim() !== "" && form.headerValue.trim() === "" ? t("Matches on the header's presence alone.") : undefined}>
                <Input id="route-header-value" maxLength={1000} value={form.headerValue} onChange={(e) => set({ headerValue: e.target.value })} placeholder="ops" data-testid="route-header-value" />
              </Field>
            </div>
          </fieldset>
          <div className="field">
            <span className="field-label">{t("Action")}</span>
            <Seg
              wrap
              label={t("Route action")}
              value={form.action}
              onChange={(action) => set({ action })}
              options={[
                { value: "webhook", label: t("Webhook") },
                { value: "forward", label: t("Forward") },
                { value: "store", label: t("Store") },
                { value: "drop", label: t("Drop") },
              ]}
            />
            <span className="field-help">
              {form.action === "webhook"
                ? t("Posts the inbound message to one webhook endpoint only.")
                : form.action === "forward"
                  ? t("Forwards the original RFC 822 message to an email address (skips auto-replies and loops).")
                  : form.action === "store"
                    ? t("Stores the message with no webhook delivery.")
                    : t("Stores the raw message as dropped, with no event or webhook.")}
            </span>
          </div>
          {form.action === "forward" && (
            <Field id="route-forward-to" label={t("Forward to")}>
              <Input id="route-forward-to" type="email" required maxLength={320} value={form.forwardTo} onChange={(e) => set({ forwardTo: e.target.value })} placeholder="ops@example.com" data-testid="route-forward-to" />
            </Field>
          )}
          {form.action === "webhook" && (
            <Field
              id="route-endpoint"
              label={t("Webhook endpoint")}
              help={endpoints.length === 0 ? t("This project has no webhook endpoints yet - create one on the Webhooks screen first.") : undefined}
            >
              <Select id="route-endpoint" className={selectClass} value={form.endpointId} onChange={(e) => set({ endpointId: e.target.value })} data-testid="route-endpoint">
                <option value="">{t("Select an endpoint")}</option>
                {endpoints.map((ep) => (
                  <option key={ep.id} value={ep.id}>{endpointLabel(ep)} ({ep.url})</option>
                ))}
              </Select>
            </Field>
          )}
          {error && <p className="text-sm text-gules-text" role="alert">{error}</p>}
        </form>
        <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
          <Button variant="secondary" onClick={onClose}>{t("Cancel")}</Button>
          <Button type="submit" form="route-form" disabled={!canSubmit} data-testid={editing ? "save-route-submit" : "create-route-submit"}>
            {pending ? t("Saving") : editing ? t("Save changes") : t("Add route")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function DeleteRouteDialog({ route, onClose }: { route: Route | null; onClose: () => void }) {
  useLocale();
  const del = useDeleteInboundRoute();
  const [error, setError] = useState<string | null>(null);
  const submit = async () => {
    if (!route) return;
    setError(null);
    try {
      await del.mutateAsync(route.id);
      toast.success(t("Route deleted"), { description: route.name });
      onClose();
    } catch (err) {
      setError(errorText(err));
    }
  };
  return (
    <Dialog open={route !== null} onOpenChange={(o) => { if (!o) onClose(); }}>
      <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md" data-testid="delete-route-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{t("Delete {name}", { name: route?.name ?? "" })}</DialogTitle>
          <DialogDescription>
            {t("Messages that matched it fall through to the next rule, or to the default fan-out when none match. Stored messages keep their history.")}
          </DialogDescription>
        </DialogHeader>
        {error && <p className="text-sm text-gules-text" role="alert">{error}</p>}
        <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
          <Button variant="secondary" onClick={onClose}>{t("Cancel")}</Button>
          <Button variant="danger" onClick={() => void submit()} disabled={del.isPending} data-testid="confirm-delete-route">
            {del.isPending ? t("Deleting") : t("Delete route")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export default function Routes() {
  useLocale();
  const [params, setParams] = useSearchParams();
  const routes = useInboundRoutes();
  const endpoints = useWebhookEndpoints();
  const update = useUpdateInboundRoute();
  const initialRecipient = params.get("recipient") ?? "";
  const [creating, setCreating] = useState(params.get("new") === "1");
  const [editing, setEditing] = useState<Route | null>(null);
  const [deleting, setDeleting] = useState<Route | null>(null);
  const [result, setResult] = useState<TestResult>(null);
  const [movingId, setMovingId] = useState<string | null>(null);

  const list = routes.data?.data ?? [];
  const endpointList = endpoints.data?.data ?? [];

  const move = async (index: number, dir: -1 | 1) => {
    const assignments = swapAssignments(list, index, dir);
    const moved = list[index];
    if (assignments.length === 0 || !moved) return;
    setMovingId(moved.id);
    try {
      // Sequential on purpose: the second PATCH must not race the first.
      for (const a of assignments) {
        await update.mutateAsync({ id: a.id, body: { position: a.position } });
      }
      toast.success(t("Route moved"), { description: moved.name });
    } catch (err) {
      toast.error(t("Move failed"), { description: err instanceof ApiError ? err.message : t("The request failed.") });
    } finally {
      setMovingId(null);
    }
  };

  const toggle = (r: Route) => {
    update.mutate(
      { id: r.id, body: { enabled: !r.enabled } },
      {
        onSuccess: () => toast.success(r.enabled ? t("Route disabled") : t("Route enabled"), { description: r.name }),
        onError: (err) => toast.error(t("Update failed"), { description: err instanceof ApiError ? err.message : t("The request failed.") }),
      },
    );
  };

  if (routes.isError) return <ErrorState error={routes.error} retry={() => void routes.refetch()} />;
  if (!routes.data) return <Loading rows={4} />;

  return (
    <>
      <PageHead
        title={t("Routes")}
        sub={t("Rules run top to bottom; the first enabled match wins. Unmatched messages are stored and sent to every active webhook.")}
        actions={(
          <>
            <CurlButton path="/v1/inbound-routes" />
            <Button onClick={() => setCreating(true)} data-testid="open-create-route"><Plus />{t("Add route")}</Button>
          </>
        )}
      />
      <div className="bench">
      {list.length === 0 ? (
        <Empty title={t("No routes yet")} action={<Button onClick={() => setCreating(true)}><Plus />{t("Add route")}</Button>}>
          {t("Without rules every inbound message fans out to all webhook endpoints. Add a rule to route one sender, mailbox or subject to a single endpoint - or to store it quietly, or drop it.")}
        </Empty>
      ) : (
        <section className="section" aria-labelledby="routes-heading">
          <div className="section-head">
            <h2 id="routes-heading">{t("Routing rules")}</h2>
            <span className="meta">{tn(list.length, "{count} rule in evaluation order")}</span>
          </div>
          <ol className="rungs" aria-label={t("Inbound routing rules")} data-testid="routes-table" data-tested={result !== null || undefined}>
            <li className="rung rung-end" data-path={result ? "pass" : undefined}>
              <span className="rung-node"><Mail aria-hidden="true" /></span>
              <p>{t("A message arrives")}</p>
            </li>
            {list.map((r, i) => {
              const seen = result?.evaluated.find((e) => e.rule_id === r.id);
              return (
                <li key={r.id} className="rung" data-testid="route-row" data-off={!r.enabled || undefined} data-path={seen ? (seen.matched ? "hit" : "pass") : undefined}>
                  <span className="rung-node" title={t("position {position}", { position: r.position })}>{i + 1}</span>
                  <div className="rung-card">
                    <div className="rung-if">
                      <b title={r.id}>{r.name}</b>
                      <span>{t("If {conditions}", { conditions: conditionsSummary(r.conditions) })}</span>
                    </div>
                    <div className="rung-then">{r.action === "webhook" ? <Webhook /> : r.action === "forward" ? <Forward /> : r.action === "store" ? <Archive /> : <CircleSlash />}<span>{actionSummary(r, endpointList)}</span></div>
                    <div className="rung-acts">
                      <Button variant="secondary" size="sm" onClick={() => toggle(r)} disabled={update.isPending} aria-pressed={r.enabled} data-testid={`toggle-${r.id}`}>
                        <Mark status={r.enabled ? "enabled" : "disabled"} label="" />{r.enabled ? t("Enabled") : t("Disabled")}
                      </Button>
                      <span className="acts">
                        <Button variant="ghost" size="icon-sm" onClick={() => void move(i, -1)} disabled={i === 0 || movingId !== null} aria-label={t("Move {name} up", { name: r.name })} data-testid={`move-up-${r.id}`}><ChevronUp /></Button>
                        <Button variant="ghost" size="icon-sm" onClick={() => void move(i, 1)} disabled={i === list.length - 1 || movingId !== null} aria-label={t("Move {name} down", { name: r.name })} data-testid={`move-down-${r.id}`}><ChevronDown /></Button>
                        <Button variant="ghost" size="icon-sm" aria-label={t("Edit")} onClick={() => setEditing(r)} data-testid={`edit-${r.id}`}><Pencil /></Button>
                        <Button variant="ghost" size="icon-sm" className="act-danger" aria-label={t("Delete")} onClick={() => setDeleting(r)} data-testid={`delete-${r.id}`}><Trash2 /></Button>
                      </span>
                    </div>
                  </div>
                </li>
              );
            })}
            <li className="rung rung-end" data-path={result && !result.matched_rule_id ? "hit" : undefined}>
              <span className="rung-node"><Webhook aria-hidden="true" /></span>
              <p>{t("No rule matched: store the message and notify all active webhooks")}</p>
            </li>
          </ol>
        </section>
      )}
      <RouteTestPanel result={result} setResult={setResult} />
      </div>
      {creating && (
        <RouteDialog
          key="new"
          route={null}
          initialRecipient={initialRecipient}
          endpoints={endpointList}
          open
          onClose={() => {
            setCreating(false);
            if (params.has("new") || params.has("recipient")) {
              const next = new URLSearchParams(params);
              next.delete("new");
              next.delete("recipient");
              setParams(next, { replace: true });
            }
          }}
        />
      )}
      {editing && <RouteDialog key={editing.id} route={editing} endpoints={endpointList} open onClose={() => setEditing(null)} />}
      <DeleteRouteDialog route={deleting} onClose={() => setDeleting(null)} />
    </>
  );
}
