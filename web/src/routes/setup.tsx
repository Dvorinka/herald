import { ArrowLeft, Check, Send, Terminal } from "lucide-react";
import { useEffect, useRef, useState, type FormEvent } from "react";
import { Link, Navigate, useNavigate, useParams, useSearchParams } from "react-router";

import { ApiError } from "@/api/client";
import { useMe } from "@/api/queries/auth";
import { useCreateDomain, useDomainRecords, useDomains } from "@/api/queries/domains";
import { useEmail, useSendEmail } from "@/api/queries/emails";
import { Call } from "@/components/brand/call";
import { Journey, Seal, type JourneyStep } from "@/components/brand/devices";
import { Glyph, Mark } from "@/components/brand/marks";
import { ErrorState, Loading, Seg } from "@/components/common";
import { DnsActions, DnsRecords, ProviderInstructions } from "@/components/dns-records";
import { Button, buttonVariants } from "@/components/ui/button";
import { Disclosure } from "@/components/ui/disclosure";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { LocaleSwitcher } from "@/components/locale-switcher";
import { authGate } from "@/lib/auth";
import { outstanding } from "@/lib/dns";
import { t, tn, useLocale } from "@/lib/i18n";
import { ProjectContext, useProject } from "@/lib/project";
import { statusOf } from "@/lib/status";

const POLL = 15_000;
const DOMAIN = /^(?=.{4,253}$)([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$/;

type Step = { t: string; d?: string | undefined };

function Rail({ steps, current, mode }: { steps: Step[]; current: number; mode: "proclaim" | "listen" | "still" }) {
  useLocale();
  const bell = useRef<SVGSVGElement>(null);
  return (
    <aside className="ob-rail" aria-label={t("Setup progress")}>
      <div className="ob-call">
        <Call bell={bell} mode={mode} wave={26} spread={0.62} clear={20} />
        <Glyph ref={bell} className="glyph" />
      </div>
      <div className="intro">
        <h2>{t("Set up herald")}</h2>
        <p>{t("Four steps from a fresh instance to your first delivered email.")}</p>
      </div>
      <ol className="steps">
        {steps.map((s, i) => (
          <li key={s.t} className={`step ${i < current ? "done" : i === current ? "current" : "upcoming"}`} aria-current={i === current ? "step" : undefined}>
            <span className="num">{i < current ? <Check aria-label={t("Done")} /> : i + 1}</span>
            <div className="min-w-0">
              <div className="t">{s.t}</div>
              {s.d && <div className="d truncate">{s.d}</div>}
            </div>
          </li>
        ))}
      </ol>
      <div className="rail-foot"><span>{t("Every step is a public API call.")}</span></div>
    </aside>
  );
}

type DomainRole = "both" | "sending" | "receiving";

function AddDomain({ onAdded }: { onAdded: (id: string) => void }) {
  useLocale();
  const [params] = useSearchParams();
  const domains = useDomains();
  const create = useCreateDomain();
  const initialRoleParam = params.get("role");
  const initialRole: DomainRole = initialRoleParam === "receiving" || initialRoleParam === "sending" ? initialRoleParam : "both";
  const [name, setName] = useState(params.get("domainName") ?? "");
  const [domainRole, setDomainRole] = useState<DomainRole>(initialRole);
  const [error, setError] = useState<string | null>(null);
  const waiting = domains.data?.data.filter((d) => d.sending && d.status !== "verified") ?? [];
  const sending = domainRole !== "receiving";
  const receiving = domainRole !== "sending";
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    const n = name.trim().toLowerCase().replace(/\.$/, "");
    if (!DOMAIN.test(n)) {
      setError(t("Enter a domain name like mail.example.com, without https:// or a path."));
      return;
    }
    setError(null);
    try {
      const d = await create.mutateAsync({ name: n, sending, receiving });
      onAdded(d.id);
    } catch (err) {
      setError(err instanceof ApiError ? err.message : t("The request failed."));
    }
  };
  const payload = domainRole === "both"
    ? `{ "name": "${name.trim() || "mail.example.com"}" }`
    : `{ "name": "${name.trim() || "mail.example.com"}", "sending": ${sending}, "receiving": ${receiving} }`;
  return (
    <>
      <h1>{t("Add the domain you send from")}</h1>
      <p className="lead">{t("A subdomain like mail.example.com keeps this mail's reputation apart from your main domain. herald lists the DNS records to publish next.")}</p>
      <div className="field mt-6">
        <span className="field-label">{t("Role")}</span>
        <div data-testid="domain-role">
          <Seg<DomainRole>
            label={t("Domain role")}
            value={domainRole}
            onChange={setDomainRole}
            options={[
              { value: "both", label: t("Send and receive") },
              { value: "sending", label: t("Sending only") },
              { value: "receiving", label: t("Receiving only") },
            ]}
          />
        </div>
      </div>
      <form className="askbar mt-6" onSubmit={(e) => void submit(e)} noValidate>
        <div className="field">
          <Label htmlFor="domain">{t("Domain")}</Label>
          <Input id="domain" value={name} onChange={(e) => setName(e.target.value)} placeholder="mail.example.com" autoComplete="off" spellCheck={false} aria-invalid={error !== null} aria-describedby={error ? "domain-error" : undefined} data-testid="domain-input" />
        </div>
        <div className="actions">
          <Button type="submit" disabled={create.isPending} data-testid="add-domain">{create.isPending ? t("Adding") : t("Add domain")}</Button>
        </div>
        {error && <p id="domain-error" className="field-help text-gules-text" role="alert">{error}</p>}
      </form>
      {waiting.length > 0 && (
        <div className="mt-10">
          <p className="subtle mb-3 text-sm">{t("Or finish one you started")}</p>
          <div className="flex flex-wrap gap-2">
            {waiting.map((d) => (
              <button key={d.id} type="button" className="chip" onClick={() => onAdded(d.id)}>
                <Mark status={d.status} label="" />
                {d.name}
                <span className="n">{d.records_found}/{d.records_required}</span>
              </button>
            ))}
          </div>
        </div>
      )}
      <Disclosure className="api" summary={<span className="inline-flex items-center gap-2"><Terminal size={16} />{t("Show the API call this step makes")}</span>}>
        <pre className="code">{`POST /v1/domains   ${payload}`}</pre>
      </Disclosure>
    </>
  );
}

function Records({ id, onBack, onContinue }: { id: string; onBack: () => void; onContinue: () => void }) {
  useLocale();
  const project = useProject();
  const records = useDomainRecords(id);
  if (records.isError) return <ErrorState error={records.error} retry={() => void records.refetch()} />;
  if (!records.data) return <Loading rows={5} />;
  const { domain: d, records: recs, instructions } = records.data;
  const left = outstanding(recs);
  const done = left.length === 0;
  const receivingOnly = !d.sending && d.receiving;
  const ses = d.provider === "ses" || d.provider === "sesv2";
  const postmark = d.provider === "postmark";
  const mailgun = d.provider === "mailgun";
  const brevo = d.provider === "brevo";
  const scaleway = d.provider === "scaleway";
  return (
    <>
      <h1>{done ? t("{name} is verified", { name: d.name }) : t("Add these records at your DNS host")}</h1>
      <p className="lead">
        {done
          ? receivingOnly
            ? d.records_required === 0
              ? t("Receiving is enabled for {name} via inbound sources.", { name: d.name })
              : t("The MX record resolves, so mail to {name} reaches herald.", { name: d.name })
            : ses
              ? t("Every record herald can check resolves. SES signs after its identity and Easy DKIM setup are complete in AWS.")
              : postmark
                ? t("Every record herald can check resolves. Postmark signs after its sender-domain setup is complete in Postmark.")
              : mailgun
                ? t("Every record herald can check resolves. Mailgun signs after its sender-domain setup is complete in Mailgun.")
              : brevo
                ? t("Every record herald can check resolves. Brevo signs after its sender-domain setup is complete in Brevo.")
              : scaleway
                ? t("Every record herald can check resolves. Scaleway signs after its sender-domain setup is complete in Scaleway.")
                : t("Every required record resolves. herald can sign and send from it now.")
          : receivingOnly
            ? t("Publish the MX record below so sending servers route mail for {name} to herald.", { name: d.name })
            : ses
              ? t("These are the records herald can check for {name}. SES owns identity verification and DKIM signing; finish that setup with the steps below.", { name: d.name })
              : postmark
                ? t("These are the records herald can check for {name}. Postmark owns sender verification and DKIM signing; finish that setup with the steps below.", { name: d.name })
              : mailgun
                ? t("These are the records herald can check for {name}. Mailgun owns sender verification and DKIM signing; finish that setup with the steps below.", { name: d.name })
              : brevo
                ? t("These are the records herald can check for {name}. Brevo owns sender verification and DKIM signing; finish that setup with the steps below.", { name: d.name })
              : scaleway
                ? t("These are the records herald can check for {name}. Scaleway owns sender verification and DKIM signing; finish that setup with the steps below.", { name: d.name })
                : t("They prove you own {name} and let your provider sign mail for it. Keep this page open while you add them; herald notices each one on its own.", { name: d.name })}
      </p>
      <div className="poll">
        <Seal of={d.records_required} done={d.records_found} size={132}>
          <div className="figure">{d.records_found}<small>/{d.records_required}</small></div>
        </Seal>
        <div className="min-w-0">
          <div className="t" aria-live="polite">
            {done ? t("All records found") : tn(left.length, "{count} record to go")}
          </div>
          <DnsActions id={id} records={recs} checkedAt={d.checked_at} every={done ? null : POLL} size="sm" />
        </div>
      </div>
      <ProviderInstructions instructions={instructions} />
      <DnsRecords records={recs} />
      <Disclosure className="api" summary={<span className="inline-flex items-center gap-2"><Terminal size={16} />{t("Show the API calls this step makes")}</span>}>
        <pre className="code">{`GET  /v1/domains/${id}/records\nPOST /v1/domains/${id}/verify   `}<span className="c">{t("# every {seconds} s while this page is open", { seconds: POLL / 1000 })}</span></pre>
      </Disclosure>
      <div className="ob-foot">
        <Button variant="ghost" onClick={onBack}><ArrowLeft />{t("Back")}</Button>
        {receivingOnly ? (
          <div className="ml-auto flex flex-wrap gap-2">
            <Link to={`/p/${project}/inbound`} className={buttonVariants({ variant: "secondary" })}>{t("Open inbound")}</Link>
            <Link to={`/p/${project}/domains/${id}`} className={buttonVariants({ variant: "primary", size: "lg" })} data-testid="finish">{t("Open domain")}</Link>
          </div>
        ) : (
          <>
            {!done && <span className="why">{t("Continue unlocks when every required record is found.")}</span>}
            <Button variant="primary" size="lg" className={done ? "ml-auto" : ""} disabled={!done} onClick={onContinue} data-testid="continue">{t("Continue")}</Button>
          </>
        )}
      </div>
    </>
  );
}

/** Accepted, sent, delivered: the three steps a test email takes. */
function testJourney(status: string | undefined): JourneyStep[] {
  const sent = status !== undefined && !["queued", "scheduled", "sending"].includes(status);
  const end = status === "delivered" ? "vert" : status === "delayed" ? "or" : status && ["bounced", "failed", "complained"].includes(status) ? "gules" : null;
  return [
    { key: "acc", label: t("Accepted"), status: "ok", state: "done" },
    sent ? { key: "sent", label: t("Sent"), status: "sent", state: "done" } : { key: "sent", label: t("Sent"), status: "pending", state: "pending" },
    end && status
      ? { key: "out", label: statusOf(status).label, status, state: "terminal", tincture: end }
      : { key: "out", label: t("Delivered"), status: "pending", state: "pending" },
  ];
}

function TestSend({ domainId, onBack }: { domainId: string; onBack: () => void }) {
  useLocale();
  const project = useProject();
  const me = useMe();
  const records = useDomainRecords(domainId);
  const send = useSendEmail();
  const [sentId, setSentId] = useState("");
  const email = useEmail(sentId, true);
  const [to, setTo] = useState("");
  const [error, setError] = useState<string | null>(null);
  const name = records.data?.domain.name ?? "";
  const target = to || me.data?.user.email || "";
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    try {
      const res = await send.mutateAsync({
        from: `herald <herald@${name}>`,
        to: [target],
        subject: t("herald is set up"),
        text: t("This test went out from {name} through herald. If you can read it, sending works.", { name }),
        tags: { kind: "setup-test" },
      });
      setSentId(res.id);
    } catch (err) {
      setError(err instanceof ApiError ? err.message : t("The request failed."));
    }
  };
  const status = email.data?.status;
  const delivered = status === "delivered";
  const outcome = status !== undefined && ["delivered", "bounced", "complained", "failed", "suppressed", "canceled"].includes(status);
  return (
    <>
      <h1>{delivered ? t("Delivered. herald is ready.") : t("Send a test email")}</h1>
      <p className="lead">
        {delivered
          ? t("It went from {name} to {target} and the receiving server accepted it. Your code can now call POST /v1/emails the same way.", { name, target })
          : t("A real email from {name}, sent through your provider like any API call. Watch it land.", { name: name || t("your domain") })}
      </p>
      {!sentId ? (
        <form className="askbar mt-8" onSubmit={(e) => void submit(e)}>
          <div className="field">
            <Label htmlFor="to">{t("Send to")}</Label>
            <Input id="to" type="email" value={to} onChange={(e) => setTo(e.target.value)} placeholder={me.data?.user.email ?? "you@example.com"} data-testid="test-to" />
          </div>
          <div className="actions">
            <Button type="submit" disabled={send.isPending || !name || !target} data-testid="send-test-email"><Send />{send.isPending ? t("Sending") : t("Send")}</Button>
          </div>
          {error && <p className="field-help text-gules-text" role="alert">{error}</p>}
        </form>
      ) : (
        <div className="mt-10" aria-live="polite" data-testid="test-status">
          <Journey steps={testJourney(status)} play />
          <div className="live-line">
            {!outcome && <i aria-hidden="true" />}
            {statusOf(status ?? "queued").label}. {delivered ? t("Accepted by the receiving server.") : outcome ? t("See the email for what happened.") : t("Following it every 1.5 s.")}{" "}
            <Link className="link" to={`/p/${project}/emails/${sentId}`}>{t("Open the email")}</Link>
          </div>
        </div>
      )}
      <div className="ob-foot">
        <Button variant="ghost" onClick={onBack}><ArrowLeft />{t("Back")}</Button>
        <Link to={`/p/${project}/overview`} className={buttonVariants({ variant: delivered ? "primary" : "secondary", size: delivered ? "lg" : "default", className: "ml-auto" })} data-testid="finish">
          {delivered ? t("Go to the overview") : t("Finish later")}
        </Link>
      </div>
    </>
  );
}

function SetupFlow() {
  useLocale();
  const project = useProject();
  const navigate = useNavigate();
  const me = useMe();
  const [params, setParams] = useSearchParams();
  const domainId = params.get("domain") ?? undefined;
  const stage = params.get("step") === "send" && domainId ? "send" : domainId ? "dns" : "domain";
  const records = useDomainRecords(domainId);
  const verified = records.data ? outstanding(records.data.records).length === 0 : false;
  // The call answers the page: it listens while herald polls DNS and sounds once when the last record lands.
  const [sounded, setSounded] = useState(false);
  const wasVerified = useRef(verified);
  useEffect(() => {
    if (verified && !wasVerified.current) setSounded(true);
    wasVerified.current = verified;
  }, [verified]);
  useEffect(() => {
    document.title = t("Set up herald");
  }, []);
  const current = stage === "domain" ? 1 : stage === "dns" ? (verified ? 3 : 2) : 3;
  const page = stage === "domain" ? 2 : stage === "dns" ? 3 : 4;
  const steps: Step[] = [
    { t: t("Create the owner account"), d: me.data?.user.email },
    { t: t("Add a sending domain"), d: records.data?.domain.name },
    { t: t("Publish its DNS records"), d: records.data ? t("{found} of {required} found", { found: records.data.domain.records_found, required: records.data.domain.records_required }) : undefined },
    { t: t("Send a test email") },
  ];
  const mode = sounded ? "proclaim" : stage === "dns" && !verified ? "listen" : "still";
  const go = (next: Record<string, string>) => setParams(next, { replace: false });

  // Setup starts from a signed-in owner account; gate like the app shell.
  const gate = authGate(me.error);
  if (gate) return <Navigate to={`${gate === "bootstrap" ? "/bootstrap" : "/login"}?next=${encodeURIComponent(`/p/${project}/setup`)}`} replace />;

  return (
    <div className="ob" data-testid="setup">
      <Rail steps={steps} current={current} mode={mode} />
      <main className="ob-main">
        <div className="ob-mhead">
          <Glyph className="size-8" />
          <span>{t("Step {page} of {total}", { page, total: steps.length })}</span>
          <span className="meter" aria-hidden="true">{steps.map((s, i) => <i key={s.t} className={i <= current ? "on" : ""} />)}</span>
        </div>
        <div className="ob-inner">
          <div className="ob-count">{t("Step {page} of {total}", { page, total: steps.length })}</div>
          <div className="ob-lang"><LocaleSwitcher /></div>
          {stage === "domain" && <AddDomain onAdded={(id) => go({ domain: id })} />}
          {stage === "dns" && domainId && <Records id={domainId} onBack={() => go({})} onContinue={() => go({ domain: domainId, step: "send" })} />}
          {stage === "send" && domainId && <TestSend domainId={domainId} onBack={() => go({ domain: domainId })} />}
          {stage === "domain" && (
            <div className="ob-foot">
              <Button variant="ghost" onClick={() => void navigate(`/p/${project}/overview`)}><ArrowLeft />{t("Back to the dashboard")}</Button>
            </div>
          )}
        </div>
      </main>
    </div>
  );
}

/** Full-screen setup at /p/:project/setup; it sits outside the app shell. */
export default function Setup() {
  const { project = "" } = useParams();
  return (
    <ProjectContext.Provider value={project}>
      <SetupFlow />
    </ProjectContext.Provider>
  );
}
