# Tracking and engagement monitoring - deep analysis

Scope: what Herald can measure across email, SMS, push, and voice, how competitors
build it, how it can be extended, and what is legally possible or prohibited.
Analysis date: December 2026. Status: implemented core (December 2026) -
granular default-off controls, consent ledger/require-consent gate, server-side
tracking_links + link stats, plaintext/SMS/push click tracking, `sms.read`,
deliverability snapshot import, plus existing DMARC/TLS-RPT/DNS/DNSBL health.
Also built: per-domain tracking overrides and tracking host, CAA visibility on
tracking-domain verification, SMS delivery_unknown reconciliation, dashboard
tracked-links and deliverability-snapshot views, and live Google Postmaster
Tools API v2 polling (env OAuth credentials; daily snapshots idempotent).
Also built: unified provider machine-open flags (`bot` / `machine_kind` from
Mailgun `client-info.bot`, SendGrid `sg_machine_open`, Postmark and Resend user
agents) and an automated Mailgun Inbox Placement runner
(`HERALD_MAILGUN_INBOX_*` env credentials; periodic seed test stored as a
`seed` deliverability snapshot). Live Mailgun placement still needs Optimize
access and a verified custom sending domain.

## 1. Verdict in one page

- Email already has the two classic mechanisms: a 1x1 open pixel and a click
  redirect (`internal/api/tracking.go`, `internal/outbox/tracking.go`). What is
  missing is per-message control, per-link analytics, bot/machine classification,
  stats integration, and deliverability signals.
- No email sender can reliably answer "did the human open it" or "is it in the
  spam folder". Apple Mail Privacy Protection, Gmail/Yahoo image proxies, Gmail
  clipping at 102 KB, image blocking, and plain-text sends break open pixels by
  design. Competitors publish the same limits (Resend, Postmark, Mailgun, SES).
  The honest signal set is: delivered, bounced, complained, clicked, replied,
  unsubscribed, plus optional machine-vs-human open classification.
- Inbox placement cannot be observed for real recipients. It can only be
  sampled with a seed list (Mailgun Inbox Ready, SES Global deliverability) or
  inferred from Gmail Postmaster Tools (domain-level spam rate, compliance,
  auth/encryption/delivery errors - aggregate, roughly 24 h lag, hidden at low
  volume) and DMARC/TLS-RPT reports. That is a separate, non-personal data
  product.
- SMS has no read receipts on SMS/MMS. Carriers only give queued/sent/delivered/
  failed/undelivered, which Herald already ingests (`internal/api/sms_webhooks.go`).
  RCS and WhatsApp do expose `read` when the recipient enables it (Twilio status
  callbacks, `EventType: READ` / status `read`). Link tracking in SMS is a
  redirect wrapper - technically simple, legally a tracking link under
  ePrivacy Art. 5(3) (EDPB Guidelines 2/2023, para. 50).
- Push has no guaranteed delivery receipt. A web-push service worker can report
  notification click/close; FCM delivery reports exist but are coarse. Voice
  gives call outcomes only (completed/busy/no-answer/failed) from provider
  webhooks - already modelled as `voice.*` events.
- Legal centre of gravity in the EU/EEA and UK: an email open pixel and a
  tracked link are storage/access on terminal equipment (ePrivacy Art. 5(3),
  transposed as France art. 82 loi 78-17, UK PECR reg. 6). They need prior
  consent unless a narrow exemption applies. CNIL's Recommendation 2026-042
  (12 March 2026) is the most concrete national text: consent for campaign
  optimisation, profiling, fraud detection, and individual deliverability
  measurement outside the narrow exceptions; list-cleaning opens may be exempt
  but only a day-granular last-open date, overwritten on each open. UK ICO
  guidance (final 29 April 2026) puts pixels and link decoration under reg. 6,
  separate from the reg. 22 marketing-email rules; the soft opt-in does not
  cover tracking; DUAA 2025 Schedule A1 exceptions are narrow and explicitly
  exclude per-user tracking.
- US email (CAN-SPAM) does not regulate pixels at all. US SMS (TCPA + CTIA)
  regulates consent to message, not engagement measurement; CTIA asks senders
  to keep consent metadata. Gmail sender rules (SPF/DKIM/DMARC, TLS, spam rate
  < 0.3%, one-click unsubscribe for bulk) do not require or prohibit tracking,
  but pixels are widely seen as a promotional signal and can hurt placement
  (Resend documents this directly).
- Practical architecture: one canonical event pipeline with a per-channel
  status model, a bot/human classifier on every pixel/click event, a consent
  gate evaluated at send time (not render time), per-message/per-link/per-domain
  configuration with project defaults, link tracking that also covers plain
  text, SMS and push deep links through the same signed token service, and
  separate non-personal deliverability data from Postmaster/DMARC/TLS-RPT.

## 2. What Herald has today (evidence)

| Capability | Location | Notes |
|---|---|---|
| Open pixel | `internal/api/tracking.go` | `GET /t/o/:token.gif`, 1x1 GIF, records `email.opened`; `isBotUA` heuristic (bot/crawler/spider/preview/scanner/headless/monitor/proxy names, empty UA = bot) sets `data.bot` |
| Click redirect | `internal/api/tracking.go` | `GET /t/c/:token`, 302 to original URL, records `email.clicked` with `data.url` and `data.bot` |
| HTML rewriting | `internal/outbox/tracking.go` | `applyTracking` rewrites `a`/`area` hrefs only; skips `/t/`, `/unsubscribe/`, `/preferences/`; plain text is never tracked |
| Token | `internal/outbox/tracking.go` | `optintoken` signed with a derived subkey, 180-day expiry, claims Purpose/ProjectID/EmailID/URL; same endpoints answer on custom and instance host |
| Per-send opt-out | `internal/outbox/tracking.go` | `X-Herald-No-Track` header, stripped before provider handoff |
| Config | migrations `20261211193213_project_tracking.sql`, `20261213045451_tracking_domain.sql` | single project switch `tracking_enabled`, plus `tracking_domain`, `tracking_domain_status` (unset/pending/verified/failed), `tracking_domain_checked_at` |
| API | `api/openapi.yaml` `/v1/settings/tracking` GET/PATCH, `/verify` | CNAME check against `HERALD_PUBLIC_URL` host; TLS terminated by operator proxy; unverified domain falls back silently |
| Resend compat | `api/openapi.yaml` `/resend/domains` | `open_tracking`/`click_tracking` both map to the single project switch and must agree; `tracking_subdomain` accepted only at creation |
| Events | `internal/api/events.go` | catalogue includes `email.opened`, `email.clicked`, `email.replied`, `email.delivered`, `sms.*`, `voice.*`, `inbound.*`, `broadcast.*`; `sms` is missing from `eventTypeNamespaces`, so unknown `sms.*` exact types pass validation while other system prefixes reject them |
| Segments | `internal/store/audience.go` | conditions on `email.opened`/`email.clicked` exclude bot-flagged events (`coalesce(ev.data->>'bot','false') <> 'true'`) |
| Broadcast insights | `internal/store/campaign_insights.go` | timeline delivered/opened/clicked (bot excluded), top 20 links with unique clicks, top 10 mailbox-provider domains, skipped reasons, `bot_events`, `tracking_enabled` |
| Stats | `internal/store/stats.go` | aggregates sent/delivered/bounced/complained/failed/suppressed/inbound.received only; `GroupBy` in domain/tag/provider/template/topic; opened/clicked absent |
| Provider feedback ingest | `internal/feedback/{resend,mailgun,postmark,sendgrid,brevo,mailjet,sparkpost,scaleway,cloudflare,ses}.go` | parses provider delivery/bounce/complaint/open/click webhooks into events; Postmark exposes `opened_at`/`clicked_at`/`clicked_link`; Mailgun `client-info.bot`, SendGrid `sg_machine_open`, and Postmark/Resend user agents normalize into `bot` + `machine_kind` |
| SMS DLR | `internal/api/sms_webhooks.go`, `internal/store/sms.go` | Twilio/Vonage/Plivo/Telnyx/HTTP webhooks; sticky statuses; generic http + Android gateway stay `sent`; Twilio 30006/30007/21610/21614 and Vonage 3/4/9 create suppressions |
| Push | `internal/api/push.go`, `push_senders.go` | Web Push (VAPID) and FCM senders; no engagement events |
| Voice | `internal/api/voice.go`, events `voice.*` examples | provider call status only; no transcription or DTMF events found |
| DMARC / TLS-RPT / Postmaster | none in Go source | no code and no spec fields; DNS setup docs mention DMARC only as text |
| Dashboard pages | `web/src/routes/analytics.tsx`, `broadcast.tsx`, `emails.tsx`, `events.tsx` | no dedicated tracking page; insights appear in broadcasts |
| Docs | `docs/api.md`, `docs/threat-model.md` | tracking domain listed as an SSRF surface; `docs/transports.md` has no tracking section |

## 3. Signal matrix - what each channel can actually tell you

Legend: Yes = reliable; Proxy = indirect/unreliable; No = not available to the
sender.

### Email

| Question | Mechanism | Accuracy | Legality (EU/EEA + UK) |
|---|---|---|---|
| Sent / accepted by provider | internal queue + provider 2xx | Yes | Not tracking |
| Delivered to mailbox server | SMTP 250 / provider delivery webhook | Yes | Not tracking |
| Deferred / delayed | 4xx, provider delay event | Yes | Not tracking |
| Bounced (hard/soft) | DSN / provider bounce webhook | Yes | Not tracking |
| Marked as spam (complaint) | provider complaint webhook / FBL | Yes, low volume | Not tracking; suppression mandatory |
| Replied | inbound mail matched to outbound Message-ID/thread | Yes if inbound routed | Not tracking of terminal |
| Unsubscribed / opted out | `List-Unsubscribe` one-click, preferences | Yes | Not tracking; required |
| Opened by a human | 1x1 pixel | Proxy. Apple MPP prefetch, Gmail proxy cache, image blocking, >102 KB Gmail clipping, plain text = no pixel. Machine opens indistinguishable without UA heuristics | Storage/access on terminal - consent unless exemption (below) |
| Opened by machine vs human | UA/IP/timing heuristics (Mailgun `client-info.bot`: apple/gmail/generic; SendGrid `sg_machine_open`; Postmark/Resend warnings) | Best effort, never absolute | Same gate; classification does not remove consent duty in EU/UK |
| Clicked a link | redirect wrapper (HTTP 302) | High, unless security scanner pre-visits; works in HTML and plain text if URLs rewritten | Tracking link = terminal access, consent unless exemption |
| How many times, when, from which device/client/locale | event per pixel/click with UA, IP, time | Opens unreliable; clicks mostly reliable; Gmail proxy hides geo/OS; Apple proxy hides everything | Consent; minimisation applies (IP/geo are personal data) |
| Which link, per recipient | per-link token with target URL | Yes | Same gate |
| Inbox vs spam placement | seed-list test or Postmaster spam rate | Sample only, never real recipients | Seed mailboxes are operator-controlled; Postmaster is aggregate |
| Domain/IP reputation, DMARC, TLS, auth pass rates | Google Postmaster Tools v2, DMARC aggregate reports, TLS-RPT | Aggregate, about 24 h lag, hidden at low volume, domain-level | Not personal data |
| "Email is being forwarded / printed" | none | No | n/a |

### SMS / RCS / WhatsApp

| Question | Mechanism | Accuracy | Legality |
|---|---|---|---|
| Accepted by platform | API 2xx | Yes | Not tracking |
| Handed to carrier, delivered, failed | DLR / status callback | Yes for aggregator numbers; Android gateway and generic HTTP sender cannot confirm | Not tracking |
| Delivered to handset | carrier DLR | Mostly yes; stays `sent` when carrier sends nothing (US/CA long-code MMS; Twilio `delivery_unknown` after 1 h) | Not tracking |
| Read | RCS/WhatsApp `read` only; recipient must enable read receipts; no SMS read receipt exists | Channel-dependent | Not tracking (recipient's own client setting) |
| Clicked a link | trackable redirect in message | High if link is present | Tracking link in a "text messaging system" is Art. 5(3) per EDPB para. 50 - consent unless exemption |
| Opted out / STOP | inbound keyword / webhook / carrier registry | Yes | Not tracking; required |
| Reply received | inbound webhook | Yes | Not tracking |

### Push / Voice

| Question | Mechanism | Accuracy | Legality |
|---|---|---|---|
| Push accepted / sent | FCM/Web Push response | Yes | Not tracking |
| Push delivered / shown | browser/FCM receipts | Proxy, platform-dependent, not guaranteed | No terminal access unless payload loads remote content |
| Push clicked | service worker `notificationclick` callback to Herald endpoint | Yes when SW registered | Beacon to sender = terminal storage/access; ePrivacy applies in EU/UK, and OS notification permission is not PECR consent |
| Voice reached / answered / busy / no answer | provider call status webhooks | Yes | Not tracking |
| Voice DTMF / IVR choice | provider `gather` webhook | Yes if IVR built | Not tracking of terminal; legitimate service interaction |
| Voicemail / recording | provider recording webhook | Yes if enabled | Call recording law (one/two-party consent) is separate and stricter |

## 4. Platform reality - what nobody can do

These are hard limits, not gaps in Herald. Competitors document the same ones.

1. **Human open detection is impossible to guarantee.** Apple Mail Privacy
   Protection preloads images through Apple's proxy, generating opens whether or
   not the recipient reads ([Postmark on MPP](https://postmarkapp.com/support/article/1257-open-tracking-and-apple-mail),
   [Postmark MPP blog](https://postmarkapp.com/blog/how-apples-mail-privacy-changes-affect-email-open-tracking)).
   Gmail caches images through GoogleImageProxy and hides geo/OS; Gmail clips
   messages over 102 KB so the pixel never loads; clients block images; plain
   text cannot carry a pixel ([Resend](https://resend.com/docs/dashboard/domains/tracking),
   [SendGrid](https://support.sendgrid.com/hc/en-us/articles/360041790933-Configuring-and-Understanding-Open-Tracking-Pixels-in-SendGrid)).
2. **Spam-folder placement for real recipients is not observable.** No sender
   API exposes it. Mailgun Inbox Ready and SES Global deliverability use seed
   mailboxes on major providers and return inbox/spam per provider
   ([Mailgun Inbox Placement](https://documentation.mailgun.com/docs/inboxready/inbox-placement-ir),
   [SES VDM](https://docs.aws.amazon.com/ses/latest/dg/vdm.html)).
3. **No SMS or MMS read receipts.** Only RCS and WhatsApp provide `read`, and
   the recipient can disable it
   ([Twilio status callbacks](https://www.twilio.com/docs/messaging/guides/outbound-message-status-in-status-callbacks)).
   Twilio advises reconciling statuses if nothing arrives within 12 h
   ([logging best practice](https://www.twilio.com/docs/messaging/guides/outbound-message-logging)).
4. **Gmail/Yahoo proxying also breaks geo/device analytics.** Mailgun classifies
   `client-info.bot` as `apple`, `gmail`, `generic`, or empty
   ([Mailgun bot detection](https://documentation.mailgun.com/docs/mailgun/user-manual/tracking-messages/open-click-bot-detect)).
   SendGrid exposes `sg_machine_open`
   ([SendGrid webhook](https://support.sendgrid.com/hc/en-us/articles/31114375851291-How-Do-I-Get-the-IP-Address-of-the-Recipient-Who-Engaged-With-the-Email)).
5. **Link previews and security scanners trigger clicks and opens.** Any bot
   heuristic is probabilistic; a click that arrives milliseconds after delivery
   from a datacentre IP is noise.
6. **Tracking changes deliverability.** Resend's own docs say open tracking
   "most likely will impact your inbox placement" and recommend disabling it
   for transactional email; Gmail sender rules add HTTPS-link and unsubscribe
   expectations, and SendGrid notes Gmail security warnings for non-HTTPS links
   from late October 2026
   ([Resend](https://resend.com/docs/dashboard/domains/tracking),
   [Gmail sender guidelines](https://support.google.com/mail/answer/81126),
   [SendGrid HTTPS](https://support.sendgrid.com/hc/en-us/articles/4447646844187-Configuring-HTTPS-Links-for-Open-and-Click-Tracking-in-SendGrid)).

## 5. Legal analysis

### 5.1 EU/EEA - ePrivacy Art. 5(3) and national law

- **Rule.** Storing information or gaining access to information already stored
  in a user's terminal equipment is allowed only with prior consent, unless it
  is solely for transmitting a communication or strictly necessary for a
  service the user explicitly requested. EDPB Guidelines 2/2023 v2.0 (adopted
  7 Oct 2024, paras 47-51) confirm that tracking pixels and tracking links -
  including tracking links sent "through any kind of text messaging systems" -
  fall under Art. 5(3), even when the storage is only a cache
  ([EDPB Guidelines 2/2023](https://www.edpb.europa.eu/documents/guideline/guidelines-22023-on-technical-scope-of-art-53-of-eprivacy-directive_en)).
  France transposes this as art. 82 of loi 78-17
  ([Legifrance](https://www.legifrance.gouv.fr/loda/article_lc/LEGIARTI000037813978)).
- **CNIL Recommendation 2026-042 (12 Mar 2026).** Applies to email tracking
  pixels; the most operationally detailed text so far
  ([English PDF](https://www.cnil.fr/sites/default/files/2026-05/recommandation_tracking_pixels_emails.pdf),
  [Deliberation](https://www.legifrance.gouv.fr/jorf/id/JORFTEXT000053876850),
  [FAQ](https://cnil.fr/fr/faq-recommandation-pixels-courriers-electroniques)).
  - Consent required for: campaign open-rate analysis and optimisation
    (including frequency and channel adaptation); building recipient profiles
    for targeting elsewhere; fraud detection (e.g. mass automated openings);
    individual deliverability measurement outside the exemption cases.
  - Consent-exempt when the pixel's exclusive purpose is: (a) authentication
    security (confirming a code email was opened on a terminal belonging to the
    intended user), or (b) individual deliverability measurement strictly
    limited to adjusting frequency or stopping sends to inactive recipients,
    including proving compliance with a legal information duty. In exemption
    (b) minimisation limits storage to the **day** (no time) of the last known
    open, **overwritten** on each new open - no history. Exemptions only cover
    emails the recipient requested or that serve a service they requested
    (transactional).
  - Consent collection: preferably at the time the email address is collected
    (with purpose list and link to detail); otherwise via a link in an untracked
    email that leads to a page requiring a positive action. Inactivity = refusal.
    Purposes must be independent and granular; one consent may combine direct
    marketing with tracking that directly serves it (e.g. personalising content
    or frequency), but unrelated purposes need separate consent. Refusal must be
    as easy as acceptance; withdrawal link in every footer using a tracked link
    (single per-recipient link for withdrawal is itself exempt as an
    authentication measure); withdrawal must be effective for future sends and
    already-sent trackers must be neutralised; no re-solicitation for about
    6 months after refusal; re-use of truly anonymised data is not covered.
  - Italy's Garante adopted aligned guidelines on 17 Apr 2026
    ([Garante](https://www.garanteprivacy.it/home/docweb/-/docweb-display/docweb/10241943)).
    Other EU states follow EDPB; check each transposition, but assume consent
    for open/click tracking in Germany, Netherlands, Spain, Nordics as well.
- **What this means for Herald.** A customer operating in the EU/EEA can only
  send tracked email to recipients whose consent the customer can demonstrate.
  Herald cannot infer that consent. Either the customer's send carries an
  explicit `tracking: false` flag, or Herald needs a per-contact consent record
  the customer manages. Offers to build "compliance" into tracked links: no.

### 5.2 UK - PECR and ICO

- ICO guidance on storage and access technologies, final 29 April 2026, puts
  PECR regulation 6 over pixels, link decoration and navigational tracking,
  separate from regulation 22's marketing-email rules; the soft opt-in does not
  cover the pixel ([ICO guidance](https://ico.org.uk/for-organisations/direct-marketing-and-privacy-and-electronic-communications/guidance-on-the-use-of-storage-and-access-technologies),
  [ICO email marketing guidance](https://ico.org.uk/for-organisations/direct-marketing-and-privacy-and-electronic-communications/guidance-on-direct-marketing-using-electronic-mail/what-else-do-we-need-to-consider/)).
- No pre-enabled non-exempt technology; consent is UK GDPR consent (affirmative
  action, specific, informed); withdrawal is treated as an erasure request for
  that data; if one technology serves several purposes and any purpose is not
  exempt, consent is needed for all.
- DUAA 2025 added Schedule A1 exceptions (statistical purposes, appearance and
  functionality, emergency assistance); the ICO describes them as narrow and
  excluding anything that identifies, tracks or monitors individuals or serves
  advertising. Per-recipient email tracking does not qualify.
- Separation of rules: consent to receive marketing (reg. 22) is not consent to
  the pixel (reg. 6). Herald must not conflate the two.

### 5.3 United States - email

- CAN-SPAM (15 U.S.C. 7701-7713; 16 CFR 316) sets no restriction on tracking
  pixels, links, or engagement data collection
  ([FTC guide](https://www.ftc.gov/business-guidance/resources/can-spam-act-compliance-guide-business),
  [16 CFR 316](https://www.ecfr.gov/current/title-16/chapter-I/subchapter-C/part-316)).
  Requirements: accurate headers and subject, ad identification, valid physical
  postal address, functioning opt-out for at least 30 days honoured within 10
  business days, no address transfer after opt-out. Transactional/relationship
  messages are exempt from most provisions but not from accurate headers.
  Penalties up to $53,088 per email. State privacy laws (CCPA/CPRA, VCDPA, etc.)
  regulate personal data generally (notice at collection, deletion rights) and
  may apply to stored open/click profiles; they do not forbid tracking.
- Practical: tracking is legal in the US for both marketing and transactional
  email; the consent gate is an EU/EEA/UK concern.

### 5.4 United States - SMS and voice

- TCPA prior express consent (written for marketing) is required to send
  autodialed texts; messaging consent rules are about sending, not measuring
  opens. CTIA's voluntary Messaging Principles (May 2023) ask senders to keep
  consent metadata (timestamp, medium, campaign, IP, number, identity)
  ([CTIA](https://api.ctia.org/wp-content/uploads/2023/05/230523-CTIA-Messaging-Principles-and-Best-Practices-FINAL.pdf)).
- FCC 47 CFR 64.1200(a)(10): a recipient may revoke consent by any reasonable
  method, including "stop", "quit", "end", "revoke", "opt out", "cancel",
  "unsubscribe" replies; honour within a reasonable time not exceeding 10
  business days; one confirmation text permitted. Effective date 11 Apr 2025;
  the "revoke all matters" clause was waived to 11 Apr 2026 by FCC DA 25-312
  ([FCC order](https://docs.fcc.gov/public/attachments/DA-25-312A1.pdf)). Later
  waivers are reported in secondary sources - verify the current date before
  relying on it ([summary](https://prospectingdata.com/compliance/sms-marketing-rules-10dlc/)).
- SMS link tracking is not a TCPA issue, but EU/EEA rules treat the tracking
  link itself as Art. 5(3) access (EDPB para. 50), so an EU recipient needs
  consent for a tracked SMS link just as for an email pixel.
- Call recording and voice monitoring: state and country wiretap/recording laws
  apply (one-party/two-party consent); separate from TCPA.
- Consent records, not tracking, are the compliance product US SMS customers
  need: an immutable `consent` log per number (source, text, timestamp, IP,
  campaign, opt-out events).

### 5.5 Platform rules

- Gmail sender guidelines (enforced ramp from Nov 2025): auth, TLS, RFC 5322,
  spam rate < 0.3 %, DMARC, one-click unsubscribe via `List-Unsubscribe` /
  `List-Unsubscribe-Post` honoured within 48 h for bulk senders
  ([guidelines](https://support.google.com/mail/answer/81126),
  [FAQ](https://support.google.com/mail/answer/14229414)). Gmail Postmaster
  Tools v2 provides Compliance status, Spam Rate, Authentication, Encryption,
  Delivery errors; data is aggregate, delayed, hidden at low volume, and some
  dashboards are DKIM-only
  ([Postmaster dashboards](https://support.google.com/mail/answer/14668346)).
- Yahoo and Outlook publish similar bulk-sender expectations; no provider
  prohibits pixels, but they feed reputation and promotional classification.
- No ESP restricts who may use tracking, but Postmark filters abusive senders
  via a blocklist for click tracking.

### 5.6 Lawful capability matrix

| Capability | US email | EU/EEA email | UK email | US SMS | EU/EEA SMS | US voice |
|---|---|---|---|---|---|---|
| Delivery/bounce/complaint events | Allowed | Allowed (not terminal access) | Allowed | Allowed | Allowed | Allowed |
| Open pixel | Allowed | Only with prior consent, or CNIL exemption (auth, day-granular list cleaning) | Only with reg. 6 consent | n/a | n/a | n/a |
| Click tracking on links | Allowed | Consent (tracking link = Art. 5(3)) | Consent (link decoration under reg. 6) | n/a | Consent | n/a |
| SMS link tracking | n/a | Consent | Consent | Allowed with TCPA consent to message | Consent | n/a |
| Storing per-recipient open/click history | Allowed (state privacy laws apply) | Consent + minimisation; no history in CNIL list-cleaning exemption | Consent; withdrawal = erasure | Permitted for message metadata; link clicks = tracking | Consent | n/a |
| IP/geo/device enrichment | Allowed | Data minimisation; avoid or hash IP; geo unreliable via proxies | Same | n/a | Same | n/a |
| RCS/WhatsApp read status | n/a | Carrier/platform signal; no sender action | Same | Same | Same | n/a |
| Seed-list inbox placement | Allowed | Allowed; seeds are not the recipients | Allowed | n/a | n/a | n/a |
| Postmaster/DMARC/TLS-RPT | Allowed, aggregate | Allowed, aggregate | Allowed | n/a | n/a | n/a |
| Consent-record ledger | Optional | Effectively required to prove consent | Effectively required (ICO accountability) | Recommended by CTIA; TCPA defence | Required basis | n/a |
| Selling/sharing engagement data | Allowed unless state law opt-out | Prohibited without separate lawful basis and consent | Same | n/a | Same | n/a |

## 6. Proposed architecture

### 6.1 Principles

1. **Off by default, per message at the lowest level.** Project default, sender
   domain default, message override, recipient suppression. One rule: most
   specific non-null value wins. This mirrors SES
   `OpenTrackingEnabled`/`ClickTrackingEnabled` per-message overrides, which
   AWS documents explicitly for "honoring per-recipient tracking consent,
   including requirements such as GDPR and the CNIL guidance on tracking
   pixels" ([SES overrides](https://docs.aws.amazon.com/ses/latest/dg/configuration-overrides.html)).
2. **One token service, any channel.** The existing `optintoken` secret/key
   machinery signs tokens for email pixel, email click, plain-text click, SMS
   link, push deep link, and unsubscribe/consent action. Token carries purpose,
   project, subject (email/message id), optional link id, target URL hash,
   expiry, and channel. Reuse `/t/c/:token` semantics for all redirect channels;
   `/t/o/:token.gif` stays pixel-only.
3. **One event envelope.** Every observation becomes an event row with
   `type`, `subject_id` (email/sms/push id), `contact_id`, `channel`,
   `occurred_at`, `received_at`, `source` (herald_pixel|herald_redirect|
   sms_dlr|provider_webhook|isotope|manual), `is_machine` (bool tri-state:
   true/false/unknown), `machine_kind` (apple|gmail|generic|scanner|null),
   and a small typed `data` JSON. Store no raw IP by default; optional hashed
   IP (keyed HMAC) or truncated /24 for abuse heuristics. UA string stored raw
   only when `tracking.store_user_agent` is on; otherwise derived client family
   only. Geo is opt-in and coarse (country) - useful and minimised.
4. **Consent is evaluated at render time on the send path, not at event time.**
   The outbox decides per message whether to inject the pixel / rewrite links.
   Consumed-by-recipient events can never be "fixed" afterwards.
5. **Deliverability data is separate from engagement data.** Postmaster,
   DMARC/TLS-RPT and seed tests are domain-level, aggregate, and non-personal.
   They live in their own tables and API and never mix with per-recipient
   contacts.
6. **Existing contracts stay additive.** Everything under `/v1`; new fields
   optional; OpenAPI first; `just web-generate && just sdk-generate`;
   `coreTables` updated for new tables; en+cs strings for UI.

### 6.2 Components

| Component | What it does | Where |
|---|---|---|
| `tracking` policy resolver | Given send request + project/domain/message/template/recipient consent, returns `{open, click, plaintext, links: allow/deny}` | `internal/outbox/` (extend `applyTracking`, add resolver) |
| Token codec | Signs/verifies optin tokens for all purposes and channels | extend `internal/outbox/tracking.go` or move to `internal/tracking/` |
| Pixel handler | `GET /t/o/:token.gif`; classify machine vs human; record event; return GIF with `Cache-Control: no-store` | `internal/api/tracking.go` |
| Redirect handler | `GET /t/c/:token`; record click; 302/307; reject open redirects; optional interstitial warning page for non-HTTPS targets | `internal/api/tracking.go` |
| Link extractor/rewriter | HTML `a`/`area` plus plain text URL detection (RFC 3986 safe scan), skip patterns (mailto, tel, `#`, unsubscribe, preferences, `data:`, `https://<tracking host>/...`), per-link opt-out marker (`data-herald-no-track`, `ses:no-track`-like) | `internal/outbox/tracking.go` |
| Bot classifier | UA/IP/timing heuristic producing `machine_kind`; shared between pixel and click; normalise incoming provider flags | `internal/tracking/classify.go` |
| Provider feedback normaliser | Map Resend/Mailgun/Postmark/SendGrid/Brevo/Mailjet/Sparkpost/Scaleway/Cloudflare/SES payloads to one event shape, including machine flags | extend `internal/feedback/` |
| DLR/status normaliser | Map SMS provider callbacks (already present) + push receipts + voice status to same envelope | extend `internal/feedback/` |
| Deliverability collector | Google Postmaster API poller, DMARC aggregate XML parser, TLS-RPT JSON parser, optional seed-list runner | new `internal/deliverability/` |
| Stats/insights | Extend SQL aggregates with opened/clicked human counts, link stats, provider breakdown | `internal/store/stats.go`, `campaign_insights.go` |
| Dashboard | Tracking page: funnel, links, timeline, clients, machines, consent coverage; per-message timeline | `web/src/routes/` |

### 6.3 Tracking domains and TLS

Today: one `tracking_domain` per project, CNAME to the `HERALD_PUBLIC_URL`
host, TLS must be terminated by the operator's proxy, silent fallback when
unverified (see `api/openapi.yaml` lines 4057-4099). Competitor baseline:

- Resend: tracking subdomain per **domain** (`links.example.com`), CNAME to
  `links1.resend-dns.com`, auto TLS, CAA record detection, old subdomains kept
  working after change, double CNAME for link + open
  ([Resend](https://resend.com/docs/dashboard/domains/tracking)).
- SendGrid: Link Branding per account with Auto SSL via Cloudflare or manual
  SSL through CDN/proxy; warns that non-HTTPS links trigger Gmail security
  warnings from late Oct 2026
  ([SendGrid](https://support.sendgrid.com/hc/en-us/articles/4447646844187-Configuring-HTTPS-Links-for-Open-and-Click-Tracking-in-SendGrid)).
- Mailgun: tracking hostnames (`email.<domain>`) with one-click Let's Encrypt
  HTTP-01 on the CNAME, HSTS, or manual CDN
  ([Mailgun](https://help.mailgun.com/hc/en-us/articles/360011566033-HTTPS-Tracking-Links)).
- Postmark: single shared `click.pstmrk.it`, HTTPS only
  ([Postmark](https://postmarkapp.com/developer/user-guide/tracking-links)).
- SES: per-configuration-set custom redirect domain with HTTPS policy
  ([SES](https://docs.aws.amazon.com/ses/latest/dg/configure-custom-open-click-domains.html)).

Recommended model:

- `tracking_domain` moves from project to **domain** (sending domain) row,
  project stays as fallback. Table `domain_tracking` (or columns on domains):
  `tracking_host`, `status`, `dns_target`, `last_checked_at`, `rcname_token`.
- One host serves both `/t/o/` and `/t/c/` so only one subdomain is needed;
  keeping the existing single-host layout is compatible.
- TLS: two modes.
  - `manual` (today): operator proxy terminates TLS; Herald verifies CNAME.
  - `managed`: Herald obtains a certificate via ACME (`certmagic`-style is
    third-party; stdlib-only option is to leave ACME to the operator's
    Caddy/Traefik, which already exists in the recommended stack). Since the
    core binary must stay dependency-light and operator proxies already
    terminate TLS in Herald deployments, the smallest correct option is to
    document the CNAME + proxy setup and add a `tls: "external" | "acme"` field
    only when an existing deployment already runs an ACME-capable proxy. Do not
    build a certificate authority client into Herald now.
- CAA check in `/verify`: return whether a CAA record blocks the operator's CA
  (same UX as Resend). Verification must never silently fall back without an
  event; record `domain.degraded` with reason `tracking_domain_unverified`.

### 6.4 Link tracking in plain text, SMS and push

- **Plain text email**: scan for `http(s)://` runs; rewrite the URL only (not
  the surrounding text). Add `tracking.plaintext` policy: `off` (default if
  pixel/click off), `html_only`, `all`. Mirror Postmark's `HtmlAndText` /
  `HtmlOnly` / `TextOnly` and Mailgun `o:tracking=htmlonly`
  ([Postmark](https://postmarkapp.com/developer/user-guide/tracking-links),
  [Mailgun](https://documentation.mailgun.com/docs/inboxready/api-reference/optimize/mailgun/messages/post-v3--domain-name--messages)).
- **Per-link opt-out**: HTML attribute `data-herald-no-track` (already used
  pattern from Postmark `data-pm-no-track`, SES `ses:no-track`) stripped from
  the rendered HTML; matching text URL skipped.
- **Skip rules**: `mailto:`, `tel:`, `sms:`, fragment-only, unsubscribe,
  preferences, one-click endpoints, the tracker host itself, and template
  placeholders not yet resolved. Respect the existing skip list
  (`HERALD_PUBLIC_URL/t/`, `/unsubscribe/`, `/preferences/`).
- **SMS**: same token service, short redirect; policy per message/sender;
  carrier character accounting includes wrapped URL length (affects segments);
  choose short host or keep long URLs in segments. Legal gate: consent for
  tracked link, see 5.4.
- **Push**: `notificationclick` in service worker posts to a tracking event
  endpoint tied to the push message; only when the recipient has consented per
  PECR/ePrivacy for that beacon. Alternative: encode click id in the URL the
  user lands on (first-party analytics), avoiding a sender-side beacon.
- **Security**: token must not be a plain base64 target URL. Sign buddy-style
  `(project, subject, link_id, target_url_hash, expiry)` and store the real
  target URL server-side (`tracking_links` table) or encrypt it inside the
  token with AES-GCM. Ensures no open redirect, no token forgery, no
  PII leak in the URL (Resend/Postmark include target; we should not).

### 6.5 Bot / machine classification

Proposed `machine_kind` values, aligned with Mailgun's vocabulary:
`apple` (user agent `Mozilla/5.0` + Apple proxy IP ranges + prefetch timing),
`gmail` (GoogleImageProxy UA or Google egress IP), `yahoo` (Yahoo proxy),
`scanner` (known security vendor UAs, datacentre ASNs, sub-second open),
`generic` (other BOT-like UA / missing UA), empty = presumed human.
Heuristics: open within <1s of delivery, UA matches known proxy, IP in known
datacentre ranges (do not ship a bulky IP database; use a small prefix check
service or rely on UA only), repeat opens from same UA interval. SendGrid's
`sg_machine_open` and Mailgun's `client-info.bot` map directly into
`data.machine_kind`. Keep `data.bot` for backwards compatibility with existing
segments and insights.

Policy: expose two metrics everywhere - `opens` (all) and `human_opens`
(where machine_kind is empty). Default visible metric = human opens. Never
present "human open" as certainty beyond "not detected as machine".

### 6.6 Deliverability monitoring (non-personal)

Herald has no DMARC/TLS-RPT/Postmaster code today. New optional module
`internal/deliverability`:

1. **DMARC aggregate reports (rua)**: parse XML (`<feedback><report_metadata>
   ... <record><row><source_ip>...<policy_evaluated>`); store per domain:
   date, source IP, count, disposition, SPF/DKIM results. Surface "unauthorised
   senders spoofing your domain" and auth failures. RFC 7489.
2. **DMARC forensic (ruf)**: rare, privacy-sensitive; parse only if customer
   opts in; treat as personal data.
3. **TLS-RPT (RFC 8460)**: JSON reports to a `tlsrpt@` mailbox; store per
   domain: MTA, success/failure counts, policy, crypto details. Surfaces
   delivery path TLS issues.
4. **Google Postmaster Tools**: the public v2 REST API
   (`gmailpostmastertools.googleapis.com`, `domains.domainStats.query`,
   OAuth scope `postmaster.traffic.readonly` plus `postmaster.domain` for
   domain listing) is now implemented in `internal/postmaster`. It polls daily
   aggregate spam rate, SPF/DKIM/DMARC success, delivery error rate and
   outbound TLS encryption rate for domains present in both Postmaster Tools
   and a Herald project, storing idempotent `deliverability_reports` rows.
   Metrics remain aggregate, about 24 h lag, hidden at low volume, and
   domain-level; the reputation dashboards are retired in v2.
5. **Seed-list placement**: implement only as an integration, not a core
   promise. Options: customer supplies seed mailboxes (Herald sends a test and
   reads placement via IMAP/Graph API to see inbox vs spam, or the customer
   labels manually); or plug into Mailgun Inbox Ready / SES Global
   deliverability API and store results. Core would be: `POST /v1/deliverability/tests`
   (renders email, sends to seed list), `GET` results with inbox/spam per
   provider, SPF/DKIM/DMARC results
   ([Mailgun API](https://documentation.mailgun.com/docs/inboxready/inbox-placement-ir)).
   Implemented as an operator opt-in background runner in
   `internal/mailguninbox`: POST `/v4/inbox/tests`, poll the result, and store
   the aggregate inbox/spam/missing breakdown as a `seed` report; the sender
   domain must exist in a Herald project.
6. **Blocklist monitoring**: check sending IP/domain against public DNSBLs
   (Spamhaus, Barracuda) and surface hits; low-risk, aggregate.

### 6.7 SMS status model correction

Current events omit explicit `sms.read` and `sms.delivery_unknown`. Add:

- `sms.read` for RCS/WhatsApp `read` callbacks (recipient-enabled only).
- `sms.delivery_unknown` derived after timeout (Twilio shows it in Insights
  after 1 h; SMS record stays `sent`).
- Reconciliation poll: for messages stuck in `sent`, poll provider API after
  12 h (Twilio best practice) and once daily. Add a worker job.
- Android gateway / generic HTTP senders: mark `delivery_unknown` with reason
  `provider_cannot_confirm` rather than leaving indefinite `sent`.

### 6.8 Voice and push

- Voice: already has success/busy/no_answer/failed. Add duration, answered_by,
  recording availability from provider payload if present; no engagement claims.
- Push: add `push.delivered` only where the platform reports it (FCM Android
  delivery reports are aggregate; Web Push has no delivery receipt). Add
  `push.clicked` via service-worker beacon tied to push message id.

## 7. Data model and retention

New tables (migration append-only, list every one in `coreTables` in
`cmd/herald/backup.go`):

- `tracking_links` - `id` (prefixed), `project_id`, `email_id`/`message_id`,
  `channel`, `target_url`, `target_url_hash`, `label` (text or null), `created_at`.
  Unique on `(project_id, message_id, target_url_hash)` so repeated links share
  a row but per-recipient token still distinguishes recipient.
- `tracking_settings` - per-project/per-domain policy: `open`, `click`,
  `plaintext`, `store_user_agent`, `store_ip_mode` (none|hmac|coarse),
  `geo` (off|country), `machine_filter` (all|human), `retention_days`.
  Per-send overrides stay in request payload, not persisted.
- `contact_consents` (or `tracking_consents`) - `project_id`, `contact_id`,
  `purpose` (`tracking.open`, `tracking.click`, `tracking.profile`,
  `marketing.email`, `marketing.sms`), `status` (granted|refused|withdrawn),
  `source`, `evidence` (text/IP truncated), `recorded_at`, `withdrawn_at`.
  Unique latest-row per `(contact_id, purpose)` or append-only with view.
- `deliverability_reports` - domain, kind (dmarc|tlsrpt|postmaster|seed),
  period_start/end, source, payload JSONB, summary JSONB.
- `domain_tracking` - per domain tracking host/status if domain-level tracking
  is built.

Reuse the existing `events` table for engagement events (`email.opened`,
`email.clicked`, `sms.*`, `push.clicked`, `voice.*`). This keeps webhooks,
SSE stream, segments, and insights working without a second event log.

Retention: default keep events for project retention (existing setting); add
`tracking.retention_days` for high-volume click/pixel rows, with a daily purge
job. Follow CNIL for exempt purposes: store no time-of-day history for the
exempt list-cleaning signal - if the customer marks a purpose as
`deliverability_exempt`, write only `contacts.last_open_date` (date only,
overwritten). Recommend 90 days default for per-event open/click history, with
instructions to shorten.

Indexes: `(project_id, type, created_at)`, `(project_id, subject_id)`,
`(project_id, contact_id)`; partition or monthly rollup when event volume grows.

## 8. API contract additions (additive, OpenAPI first)

- `GET/PATCH /v1/settings/tracking` - add `open`, `click`, `plaintext`,
  `store_user_agent`, `store_ip_mode`, `geo`, `machine_filter`,
  `retention_days`, and `domains[]` override block. Keep
  `tracking_enabled` as the master switch for backward compatibility; `open`
  and `click` default to it.
- `POST /v1/settings/tracking/verify` - return CAA status and reason codes;
  keep `tracking_target_host`.
- Send payload (`POST /v1/emails`, `/v1/broadcasts`, SMS, push): add
  `tracking: { open?: bool, click?: bool, plaintext?: "off"|"html"|"all" }`.
  Map Resend/SES-style per-send headers where they arrive
  (`X-Herald-No-Track` stays). Add `X-Herald-Track: open=off,click=on` style
  optional header only if needed for SMTP path.
- `GET /v1/tracking/links?message_id=` - per-link stats (clicks, unique
  clicks, last clicked, top recipients opt-in). Extend broadcast insights
  link list to include link id and per-link human clicks.
- `GET /v1/events?type=email.opened` already supports filtering; add
  `machine=false` query.
- Contacts: `PUT /v1/contacts/:id/consents` (purpose set, evidence, source) and
  `GET /v1/contacts/:id/consents`. If the customer manages consent externally,
  an optional send-time check against their endpoint (`netguard`-protected)
  or a simple `recipient_consent` flag in the send payload covers v1.
- `POST /v1/deliverability/tests` and `GET /v1/deliverability/tests/:id` for
  seed tests; `GET /v1/deliverability/reports?domain=&kind=` for DMARC/TLS-RPT/
  Postmaster snapshots; `GET /v1/settings/deliverability` for rua/tlsrpt
  addresses.
- Stats: extend `EmailStats` with `opened`, `human_opened`, `clicked`,
  `human_clicked`; add `group_by` values `mailbox_provider` and `tracking_domain`
  only if the SQL can do it cheaply; keep current group-bys.
- Webhooks: emit `email.opened` / `email.clicked` with `data.machine`,
  `data.machine_kind`, `data.client`, `data.geo_country` only when configured;
  add `sms.read`, `sms.delivery_unknown`, `push.clicked`,
  `deliverability.placement_test_completed` if useful. New event types must be
  in the `eventTypes` catalogue and namespace map. Fix the missing `"sms"` in
  `eventTypeNamespaces` at the same time.
- MCP/CLI/SDK: generated from OpenAPI. Add MCP tools for tracking settings,
  link stats, deliverability reports (45 tools today).

## 9. Analytics and visualisation

Per message and per broadcast:

- Funnel: sent -> delivered -> (human) opened -> clicked -> replied ->
  converted; separate machine opens and bounces/deferrals.
- Timeline: delivered/opened/clicked over time, with machine opens shown as
  striped or toggleable, matching existing `BroadcastInsights` timeline but
  extended to human opens and delayed deliveries.
- Links table: target URL, label, total clicks, unique clicks (human first),
  click-through rate (unique clicks / delivered), first/last click, per-link
  opt-out status. Postmark-style "unique per recipient per link".
- Client breakdown: client family (Mail app, Gmail app, Outlook, webmail,
  Apple Mail, unknown/proxy), OS, device type where trustworthy; label proxy
  results as "proxy" not "Apple iPhone".
- Mailbox provider breakdown: already top 10 domains; add per-provider
  delivery/bounce/complaint/human-open/click rates (Mailgun Inbox Ready and
  SES VDM do this).
- Per contact: timeline on contact page (sent, delivered, opened human,
  clicked link label, replied, unsubscribed) - respecting consent and
  retention.
- Deliverability dashboard: per-domain spam rate, compliance checklist
  (SPF/DKIM/DMARC/TLS/one-click), DMARC failure sources (spoofing), TLS-RPT
  failures, seed placement last run; domain-level only.
- Maps: do NOT build geo heat maps by default - geo is proxy-poisoned and
  personal data. Offer country counts only when geo explicitly enabled.
- Comparison views: campaign A/B by human open and click, weekday/hour heat
  map labelled as observed (not predictive - roadmap explicitly excludes
  send-time optimisation).

## 10. Customisability

Matrix of what a customer can configure, from coarse to fine:

| Layer | Controls | Default |
|---|---|---|
| Instance | public URL, allowed tracking hosts, ACME/proxy option | off |
| Project | master switch, open, click, plaintext, retention, store UA/IP/geo, machine filter | all off |
| Sending domain | tracking host, TLS mode, open/click default, verified CNAME/CAA | inherits project |
| Template | fixed links marked untracked; pixel placement top/bottom or manual placeholder | bottom, auto |
| Message | explicit `tracking` object; per-link `data-herald-no-track`; channels | inherits domain |
| Recipient | consent flags per purpose; per-contact suppression; CNIL exempt-mode day-only signal | no consent = no tracking |
| Webhook | event filter per endpoint (existing); include machine events or not | human only |
| API/UI | metric toggles (all opens vs human opens), time zone, bucket size | human opens |
| Data | export columns, retention, hash-salt per project, opt-out of geo | minimised |

Also let customers embed their own tracking proxy: resend-compatible
`tracking_subdomain` already exists; keep custom host working across changes
(previous hosting records kept active so already-sent links keep resolving -
Resend keeps old tracking CNAMEs as inactive for this reason).

## 11. Integrations and connections

- **Webhooks + SSE**: already present; add new event types and carry
  machine flags. Deliver at least once; retries exist.
- **SDKs** (Go, TypeScript, Python) + **CLI** + **MCP**: generated from OpenAPI;
  expose tracking settings, link stats, deliverability snapshots.
- **External ESP event import**: already implemented for Resend, Mailgun,
  Postmark, SendGrid, Brevo, Mailjet, Sparkpost, Scaleway, Cloudflare, SES
  (verify SES covers open/click in `internal/feedback/ses.go` too). Normalise
  machine flags there so imported data matches native events.
- **Analytics/BI/CX**: webhook fan-out to PostHog, GA4 (Measurement Protocol),
  Matomo, Segment, Rudderstack, n8n, Zapier, Make; no first-party code needed,
  just documented webhook recipes and a generic HMAC-signed webhook with
  retries. Add an S3/Parquet export job later if data volume justifies it.
- **CRM/marketing**: HubSpot, Salesforce, Brevo, ActiveCampaign via webhooks;
  contact event timeline mapped to their event APIs. No native connector build
  until a concrete customer asks (ponytail).
- **Consent platforms**: OneTrust, Didomi, Cookiebot, Axeptio can push consent
  webhooks to Herald `PUT /v1/contacts/:id/consents`; or Herald can call the
  customer's consent API at send time (netguard-protected).
- **Postmaster/DNS**: documented rua/tlsrpt setup (Herald can generate the
  DNS TXT values per domain); Postmaster snapshot export/import; periodic DNS
  check for SPF/DKIM/DMARC/TLS-RPT presence (reuse domain verify checks).
- **Seed placement**: integration endpoint for Mailgun Inbox Ready / SES
  Global deliverability results, or self-hosted seed test.
- **Blocklists/DNSBL**: periodic checks.
- **Google Analytics/PostHog click-out attribution**: first-party click ID in
  the redirect destination (`?herald_click=<id>`) lets customers attribute
  outside the inbox (Resend calls this "track outside the inbox"); opt-in per
  message because it leaks the click ID to the destination.
- **Inbox providers**: Gmail Postmaster; Yahoo Postmaster (sender hub), Microsoft SNDS (IP-level, application required); no write APIs.

## 12. Competitor benchmark

| Capability | Resend | Postmark | SendGrid | Mailgun | SES | Herald today |
|---|---|---|---|---|---|---|
| Open pixel | 1x1 GIF, deterministic; warns inaccuracy | 1x1 pixel, HTML only, 45-day individual open storage | 1x1 pixel, unique vs total | 1x1 `.png`, top/bottom placement | 1x1 GIF, placeholder insertion, 60-day metric retention | 1x1 GIF |
| Click tracking | link rewrite on tracking subdomain | `click.pstmrk.it`, HTML+text modes, per-link `data-pm-no-track`, links never expire | link rewrite + Link Branding, Auto SSL | link rewrite, per-message override, HTTPS via Let's Encrypt | link rewrite, custom redirect domain, `ses:no-track` | link rewrite HTML only |
| Per-message override | domain-level only (API create/update) | server + message via `X-PM-TrackLinks` | account/brand | `o:tracking`, `o:tracking-opens`, `o:tracking-clicks` | `OpenTrackingEnabled`/`ClickTrackingEnabled` DISABLED/ENABLED, documented for GDPR/CNIL | `X-Herald-No-Track` |
| Machine/bot flag | docs warn | docs warn | `sg_machine_open` | `client-info.bot`: apple/gmail/generic | docs warn | `data.bot` UA heuristic |
| Tracking domain | per domain, CNAME, auto TLS, CAA check | shared gizmo | Link Branding + Auto SSL | `email.<domain>` + Let's Encrypt | per config set custom domain + HTTPS policy | one per project, operator TLS |
| Unique vs total opens | both | both (webhook `PostFirstOpenOnly`) | event webhook per open; app shows unique | both | counts | timeline events |
| Inbox placement | none (docs only) | none | none (seed via partners) | Inbox Ready seed API | VDM Global deliverability | none |
| Postmaster/DMARC | dashboard warnings | n/a | domain auth checks | domain verification | VDM dashboard | none |
| SMS DLR | not core | n/a | n/a | n/a | n/a | yes (Twilio/Vonage/Plivo/Telnyx/HTTP) |
| SMS read | n/a | n/a | n/a | n/a | n/a | missing (RCS/WhatsApp only via provider) |
| Push engagement | n/a | n/a | n/a | n/a | n/a | none yet |
| Voice status | n/a | n/a | n/a | n/a | n/a | yes |

## 13. Phased roadmap

Estimates are inference; verify against the codebase before scheduling.

**Phase 0 - correctness and small wins (low risk, no new policy surface)**
- Add `sms` to `eventTypeNamespaces`; add `sms.read` and
  `sms.delivery_unknown` events; timeout worker for `sent` SMS; daily
  reconciliation hook for providers with fetch APIs.
- Normalise provider machine flags (`sg_machine_open`, Mailgun
  `client-info.bot`, Postmark/Resend UA patterns) into `data.machine` and
  `data.machine_kind` in `internal/feedback/`.
- Extend `EmailStats` with human/total opened and clicked; extend broadcast
  insights per-link counts.
- Add `tracking` object per send (OpenAPI first) and resolver order
  message > domain > project; keep `X-Herald-No-Track`.

**Phase 1 - legal gate and link service (medium risk, touches send path)**
- `contact_consents` table + API; resolver treats missing consent as tracking
  off when project sets `consent_required=true`.
- `tracking_links` table and opaque token with server-side target; keep old
  tokens valid for 180 days.
- Plain-text link rewriting (`off|html|all`), per-link opt-out attribute.
- Machine-vs-human metrics in UI and webhooks; default UI shows human opens.

**Phase 2 - domains and deliverability (medium risk, new subsystem)**
- Domain-level tracking config, CAA check, never-silent fallback, old host
  keeps working; TLS stays operator-proxy with clear docs.
- Deliverability module: DMARC aggregate parser, TLS-RPT parser, DNS
  checklist, Postmaster snapshot import, DNSBL checks.
- Seed placement integration (customer-supplied or provider API).

**Phase 3 - other channels (medium risk)**
- SMS link tracking through the same token/redirect with consent gate and
  segment-length accounting; SMS reconciliation.
- Push clicked events (SW beacon) and push delivery where platform reports it.
- Voice answered/duration enrichment; optional DTMF events.

**Phase 4 - ecosystem (low risk)**
- SDK/MCP/CLI coverage of new endpoints, integration recipes (PostHog, GA4,
  n8n, CRM, consent platforms), Parquet/S3 export if demanded.
- Optional GeoIP country-level enrichment behind explicit setting.

Non-goals: predictive send-time optimisation, A/B testing framework, AI
scoring, "inbox vs spam" for real recipients, guaranteed human open detection.
These are either impossible or were explicitly "not planned yet" in `ROADMAP.md`.

## 14. Open questions and residual risk

1. Google Postmaster API: v2 is publicly documented and the poller is built;
   live data still requires each sending domain to be registered and verified
   in Postmaster Tools under the authorized Google account (the initial
   `contact.dvorak@gmail.com` setup currently has no registered domains).
   The v2 API also exposes `domains.create`, `getVerificationToken` and
   `verify` (TXT/CNAME) for automated registration, but those write methods
   require the broader `https://www.googleapis.com/auth/postmaster` scope; the
   current poller token is read-only (`postmaster.traffic.readonly` +
   `postmaster.domain`).
2. Current FCC "revoke all" waiver status: DA 25-312 set 11 Apr 2026, later
   waivers reported by secondary sources; verify from FCC primary source before
   advising US SMS customers.
3. SMS read receipt coverage: RCS/WhatsApp only and recipient-controllable;
   carriers may report RCS `read` only on some routes.
4. Email read detection in EU/EEA: even with consent, CNIL requires evidence,
   withdrawal effective including already-sent mail, granular purposes, and no
   re-solicitation for ~6 months after refusal - a product UI for consent
   evidence is effectively required for EU customers.
5. Tracking effect on deliverability: open pixels and non-HTTPS links can hurt
   placement; default off remains correct, and HTTPS tracking hosts are
   strongly preferred (Gmail late-Oct 2026 link warnings).
6. Token design: replacing embedded target URL with opaque link id is a
   breaking change for already-sent links - keep both formats for token expiry
   window and dual-read.
7. Plain-text rewriting changes byte content and can break DKIM signatures if
   a provider signs after Herald rewrites. Herald rewrites in the outbox before
   provider handoff (same as HTML today), so DKIM is applied downstream -
   verify all send modes (SMTP relay included) still rewrite before signing.

