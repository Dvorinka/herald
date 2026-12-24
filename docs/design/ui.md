# Dashboard UI proposal

Status: **shipped (v0.2+)** - the implemented information architecture; §5 proposals and §7 gaps are historical where the app has since shipped them. Per-screen release labels below are the original plan. This
document describes the information architecture, every screen area in ROADMAP
§6, the critical flows, and the proposals that go beyond the roadmap. The
visual language is in [system.md](system.md). A clickable static prototype is
in [prototype/](prototype/index.html), which opens from disk with no build
step, and the renders are in [screens/](screens/).

Ground rules this proposal follows:

- **Every UI action is a public API call.** Each screen below lists the calls
  behind its actions. Where the v0.1 contract in [docs/api.md](../api.md) does
  not have the call yet, it is listed in [§7 API gaps](#7-api-gaps).
- **Nothing dead.** A screen appears in navigation in the release that ships
  its API, not before. There are no "coming soon" items.
- **The UI explains the pipeline.** The status model, retries, durability and
  suppression rules in ROADMAP §4 are drawn on screen, not left to the docs.
- **One device per screen, room around it.** Each screen leads with one visual
  that explains its state (system.md §5) and shows fewer facts, larger. The
  rest sits behind tabs, *All fields* and links.

All sample data in the prototype is fictional (`acme.test`, `example.com`,
`example.net`).

Contents:
[1 Navigation](#1-information-architecture-and-navigation) ·
[2 Shared patterns](#2-shared-patterns) ·
[3 Screens](#3-screens) ·
[4 Critical flows](#4-critical-flows) ·
[5 Proposals beyond the roadmap](#5-proposals-beyond-the-roadmap) ·
[6 Decisions for the owner](#6-decisions-for-the-owner) ·
[7 API gaps](#7-api-gaps) ·
[8 Prototype and renders](#8-prototype-and-renders)

---

## 1. Information architecture and navigation

### 1.1 Sitemap

Grouped by the job a person is doing, not by table name. Release tags show
when each item first appears in navigation.

```
[project switcher]                         v0.2
Search / command palette   Ctrl K          v0.2
Overview                   G O             v0.2

Mail
  Emails                   G E             v0.2
  Inbound                  G I             v0.2  (routes view v0.4)
  Routes                                   v0.4
  Templates                G T             v0.2
  Sandbox                                  v0.2  (test mode only)

Audience
  Contacts                 G C             v0.3
  Segments & topics                        v0.3
  Broadcasts               G B             v0.3
  Triggers                                 v0.3

Deliverability
  Domains                  G D             v0.2  (health v0.5)
  Providers                                v0.2  (health v0.5)
  Suppressions             G S             v0.2
  Analytics                                v0.5
  Costs                                    v1.5

Developers
  API keys                 G K             v0.2  (ingest tokens on the same screen)
  Webhooks                 G W             v0.2
  Event log                G L             v0.2  (proposal P4)

Settings                                   v0.2 -> v1.0
  Project · Members · Security · Retention · Tracking · Rate limits · Audit log
[instance health footer]                   v0.2  (proposal P8)
[account menu]                             v0.2
```

A v0.2 instance therefore shows Overview, Emails, Inbound, Templates, Sandbox,
Domains, Providers, Suppressions, API keys, Webhooks, Event log and Settings.
Audience appears with v0.3, Routes with v0.4, Analytics with v0.5.

Sidebar counters appear only for things that need a person: inbound messages
that failed processing, failing webhook endpoints, domains not verified, and
the setup steps still left on the Overview item while the first-run checklist
is unfinished (§4.1 step 4). They use the status mark of the problem and a
number, never a red badge with no meaning.

### 1.2 Workspace-first URLs and switcher

Top of the sidebar: the active workspace's blazon (system.md §5), name, mode
and a one-line summary ("Live · 3 domains"). Opens a `DropdownMenu` with a
search field (`Command`), the user's workspaces with their roles, and *Create
project* for owners and admins. Root-level URLs (`/overview`, `/emails`,
`/inbound`, `/domains`, `/api-keys`, `/webhooks`, `/settings`, ...) resolve
automatically into the user's active workspace (Resend-style - no project setup
required). Canonical project URLs (`/p/acme-billing/emails`) keep working so
links pasted into chat open the right workspace when a user belongs to
several. A project the user has no membership in returns a 404, not an empty
screen. A user with one workspace and zero organizations keeps a minimal
sidebar without the `Instance` group (`Projects`, `Organizations`); Settings
links to both, so the routes stay reachable without cluttering new accounts.

### 1.3 Live and Test

A segmented *Live / Test* switch in the topbar selects which traffic every
screen shows: messages sent with `hk_live_` keys or with `hk_test_` keys.

- Test is marked by a hatched ink band under the topbar (system.md §8), so a
  screenshot of test data can never be mistaken for production.
- In Test, *Sandbox* is the inbox of what would have been delivered.
- The mode is in the URL (`?mode=test`) and the palette, so it survives reload
  and sharing.

See [screens/overview-light.png](screens/overview-light.png) for Live; the
prototype shows Test with `?mode=test`.

### 1.4 Command palette and global search

`Ctrl K` / `⌘ K`, or the search field at the top of the sidebar. One input
does three things:

1. **Jump by id.** A pasted id is recognised by prefix and opens directly:
   `em_` email, `in_` inbound message, `ev_` event, `we_` webhook endpoint,
   `wd_` webhook delivery, `dom_` domain, `pv_` provider, `con_` contact
   (v0.3), `bc_` broadcast (v0.3). Provider message ids and RFC 5322
   `Message-ID` values also resolve.
2. **Search by address, subject or domain.** Results are grouped (Emails,
   Inbound, Suppressions, Contacts, Domains), five per group, with status
   marks, so typing `jordan.lee@` shows their last emails *and* the fact that
   the address is suppressed. *Show all* opens the filtered list view.
3. **Run actions.** Send test email, Add domain, Create API key, Add webhook
   endpoint, Switch project, Toggle theme, Toggle Live/Test, each with its
   shortcut.

[screens/palette-light.png](screens/palette-light.png)

List filters share one **query syntax** so a palette search and a list filter
are the same string and the same URL:

```
status:bounced  to:jordan.lee@example.com  from:billing@mail.acme.test
domain:mail.acme.test  tag:invoice=INV-2026-0142  subject:"invoice"
after:2026-12-01  before:2026-12-08  provider:ses  id:em_2xK9fQ7mRw4k
```

Free text searches address and subject. Tokens render as removable chips in
the filter bar.

### 1.5 Keyboard map

| Keys | Action |
|---|---|
| `Ctrl K` / `⌘ K` | Command palette |
| `/` | Focus the filter field of the current list |
| `G` then a letter | Go to a screen (letters in §1.1) |
| `J` / `K` | Next / previous row in a list |
| `Enter` | Open the selected row |
| `Esc` | Close the topmost layer; from a detail page, back to the list with the row still selected |
| `[` / `]` | Previous / next item while on a detail page |
| `C` then `I` | Copy the id of the current item |
| `R` | Refresh a list; on a webhook delivery, replay (with confirm) |
| `?` | Keyboard shortcuts sheet |

Shortcuts are shown next to their nav items and actions, and in tooltips.
Single-letter shortcuts are disabled while typing in a field.

### 1.6 URL state

Everything that changes what is on screen lives in the URL: project, mode,
filters, sort, selected tab (`?tab=raw`), range on charts, the selected row.
Back and forward behave, and any view can be pasted into an issue.

---

## 2. Shared patterns

### 2.1 List anatomy

Page head (title, one-line description, primary action), a filter bar (search
with query tokens, time range, a few selects), status facets with counts, then
the table and a footer with the count, cursor pagination and the key hints.

- Rows are 56 px and two-line (who, then what), newest first, with a sticky
  header. Status leads each row as mark + word.
- Columns are chosen per screen and can be hidden; the choice is stored per
  user.
- **Live arrivals** (proposal P5): new rows never push the list while a person
  is reading it. A bar says "3 new emails" and inserts them on click or `R`.
- Pagination is cursor based, matching the API (`limit`, `cursor`). Counts are
  shown as exact up to 10,000 and as "10,000+" past that, so a count never
  needs a full table scan.

### 2.2 Detail anatomy

Breadcrumb, a status pill with a short qualifier ("hard bounce, 2 h ago"),
the title (the subject or name), who it was to and from, and the actions.
Below that:

1. **Journey.** The pipeline from ROADMAP §4.2 or §4.4 as milestones on a
   line, each done, terminal (larger, hatched in its tincture) or not reached
   (dashed).
2. **Notice** when something went wrong: a title that names the problem in
   plain language, one or two sentences, the next action (proposal P2).
3. **Tabs** for the data: timeline, content, raw, related objects, the API
   object as JSON.
4. **Aside** (340 px) with five facts and *All fields* for the rest.

On phones the aside moves below the tabs and the journey turns vertical ([screens/email-detail-phone-light.png](screens/email-detail-phone-light.png)).

### 2.3 Time

Tables show relative time for the last 24 h ("4 min ago") and short absolute
times past that ("Dec 6, 14:02"). The full RFC 3339 value, in UTC and in the
viewer's zone, is in the tooltip and in every detail aside. Timelines show the
absolute time plus the delta from the previous event ("+2 m 0 s"), because the
gaps are what explain retries. The zone is a user preference (default: the
browser's), shown in the settings menu.

### 2.4 Ids and copy

Every id is set in mono with a copy button next to it. Copy shows a check for
1.2 s and announces "Copied" to screen readers. Long values (DNS records,
secrets, headers) copy the full value even when the cell truncates.

### 2.5 API mirror

(proposal P3) Lists, detail pages and forms have *Copy as cURL*, which copies
the exact request behind the view with the key replaced by `$HERALD_API_KEY`.
Multi-step screens such as onboarding have a *Show the API calls this step
makes* disclosure. This teaches the API in the place people already are and
keeps the "nothing is UI-only" rule visible.

### 2.6 Secrets

API keys, ingest tokens and webhook signing secrets are shown **once**, in a
dialog that cannot be dismissed by clicking outside. It has the value, a copy
button, and an *I have stored it* checkbox that enables *Done*. Afterwards only
the prefix and last four characters are shown (`hk_live_…7Qm2`). Provider
credentials are write-only: the form shows "Set on Dec 2 by Sam Ortiz" and a
*Replace* action, never the value.

### 2.7 Confirmations

- Reversible actions (replay, reprocess, pause) run immediately and show a
  toast with the result.
- Destructive actions (revoke key, delete domain, remove suppression, delete
  endpoint, cancel broadcast) open an `AlertDialog` that states the
  consequence in one sentence. Deleting a domain or a project, or revoking a
  live key that was used in the last 24 h, requires typing its name.
- Button labels are the verb: *Revoke key*, then the toast says *Key revoked*.

### 2.8 Empty, loading and error states

| State | Treatment |
|---|---|
| First use (nothing yet) | The quiet trumpet (system.md §5), one sentence on what the screen will show, the primary action, and the API call to do it from code. No other illustration. |
| Filtered to nothing | "No emails match `status:complained` in the last 7 days" plus *Clear filters*. |
| Loading | Skeleton rows at real row height, after 200 ms only (no flash on fast loads). Lists keep the old rows dimmed while a filter change loads. |
| Partial failure | The panel that failed says what failed and offers *Retry*; the rest of the page stays usable. |
| Error | What happened, the API error `code`, the request id with copy, and *Retry*. Errors never apologise and never say "something went wrong". |
| No permission | Which role is needed and who the project owners are. |

Examples are drawn on [screens/system-light.png](screens/system-light.png).

### 2.9 Roles

ROADMAP v0.2 roles: `owner`, `admin`, `developer`, `viewer`. Controls a user's
role cannot use are hidden in menus and disabled in place with the reason
("Admins and owners can revoke keys"), so a viewer still learns what is
possible.

| Area | viewer | developer | admin | owner |
|---|---|---|---|---|
| Read logs, events, domains | yes | yes | yes | yes |
| Send test, replay webhook, reprocess inbound | - | yes | yes | yes |
| API keys, ingest tokens, webhooks | - | yes (own keys) | yes | yes |
| Domains, providers, suppressions, templates | - | yes | yes | yes |
| Broadcasts | - | draft | send | send |
| Members, retention, rate limits | - | - | yes | yes |
| Delete project, transfer ownership | - | - | - | yes |

This split is a proposal; ROADMAP names the roles but not their permissions.

### 2.10 Live updates

Lists, detail timelines, DNS checks and webhook deliveries update while open.
The proposal is one Server-Sent Events stream of the project's events
(see [§7](#7-api-gaps)), filtered on the client. A small *Live* indicator in
the filter bar shows the connection; when it drops, the indicator says
*Paused, reconnecting* and the list still works.

---

## 3. Screens

Each screen lists purpose, layout, components, primary actions with their API
calls, states, and release. Screens drawn in the prototype link to their
renders.

### 3.1 Onboarding - v0.2

**Purpose.** Take a new operator from an empty instance to a verified domain
and a delivered test email, which is the v0.2 exit criterion.

**Layout.** No app shell. An ink rail on the left with the glyph and its
call, *Set up herald* and the steps; the step on the right with a 44 px title
and plenty of room; a footer with *Back*, *Finish later* and the primary
action. On phones the rail becomes a slim ink header with a five-part progress
meter.
Steps (4-step journey): 1 Create the owner account, 2 Add a sending domain,
3 Publish its DNS records, 4 Send a test email. No manual project-creation
step exists: herald provisions the account's default workspace automatically,
and operators can rename it later in Projects.

**Step 3** (drawn) shows a seal with one segment per required record ("4/5"),
*One record to go*, and the records with a copy button per value, *Copy as zone
file*, and a live check that polls every 30 s and marks each record *Found*,
*Not found* or *Differs* (with the value found). *Continue* stays
disabled with the reason in text ("Waiting for 1 required record") and DMARC is
marked optional. *Finish later* is always available: setup is a checklist on
Overview afterwards, not a wall.

**Step 4** sends to the operator's own address from the new domain and shows
the email's live timeline inline, ending on *Delivered* or on the explanation
of what happened.

**API.** `GET /v1/me` (which provisions the personal project when needed),
`POST /v1/domains`, `GET /v1/domains/:id/records`, `POST
/v1/domains/:id/verify`, `POST /v1/emails`, `GET /v1/emails/:id`.

**States.** DNS lookups failing on the instance (resolver down) are shown as
an instance problem, not as "records not found".

[screens/onboarding-light.png](screens/onboarding-light.png) ·
[dark](screens/onboarding-dark.png)

### 3.2 Overview - v0.2

**Purpose.** Answer "is mail flowing, and does anything need me" in five
seconds.

**Layout.** Top to bottom, with room between:

- **Hero:** an ink card with the glyph and its call, *Sent in the last 24
  hours* as one 72 px figure, and four facts (delivered, bounced, complaints,
  received).
- **Needs attention:** at most three linked cards (a failing endpoint, failed
  inbound, an unverified domain), each one sentence and a link. For new
  projects this becomes the setup checklist.
- **Outcomes** as a hatched meter with a legend, and **bounce rate** and
  **complaint rate** as tick gauges with the alert threshold (bounce 2 %,
  complaint 0.1 %, the ROADMAP v0.5 levels) as an ink tick, plus the peak in
  the range.
- **Sent per hour:** volume as an ink line over a faint area with a peak
  flag on the busiest hour, and below it, on its own
  scale, *Exceptions* as hatched bars (bounced, complained, failed). Two
  charts, one axis each, a tooltip per hour and a table view.

Queue depth and workers live behind the *Workers healthy* line in the sidebar
footer (instance health), not on the overview.

**Actions.** Range (24 h, 7 d, 30 d), domain and tag filters, *Send test
email*. Every number links to the filtered list behind it.

**API.** `GET /v1/stats` (gap), `GET /v1/emails?status=…`, `GET
/v1/instance/health`.

[screens/overview-light.png](screens/overview-light.png) ·
[dark](screens/overview-dark.png)

### 3.3 Emails - v0.2

**Purpose.** Find any outbound message and see exactly what happened to it.

**List.** A pulse strip on top: the total for the range and the last 160
messages as ticks, exceptions in their tinctures. Then search with query
tokens and a time range; status facets with counts (All, Delivered, In flight,
Delayed, Bounced, Complained, Failed, Suppressed); columns Status, To and
subject (two lines), Tag, Sent. From, provider and the rest are in the column
picker. Rows with several recipients show the first and "+2". `J`/`K` moves,
`Enter` opens.

**Detail** (the most important screen in the product):

- **Journey:** Accepted → Not suppressed → Sending (with attempt count) →
  Sent → final outcome. Scheduled emails show a Scheduled stage with
  the time and a *Cancel* action.
- **Notice** (proposal P2): a rule-based explanation from the events, titled
  with the problem, for example *The mailbox does not exist*: "The receiving
  server for example.net said the mailbox does not exist (550 5.1.1). herald added the address to suppressions, so
  later sends to it are blocked." with *View suppression* and *Remove
  suppression*.
- **Timeline tab:** every event, oldest first, with mark, a one-line summary
  first and the event type after it in subtle mono, the raw provider or SMTP response, the actor (API key name
  or user), absolute time and delta. Retries show their attempt number and the
  backoff that followed. Events that arrived after a final status are drawn
  with a dashed note: "Arrived after a final status. Recorded; status stays
  Bounced." This makes the forward-only rule from §4.2 visible.
- **Preview tab:** HTML in a sandboxed iframe (no scripts, remote images off
  until asked), text version, desktop/mobile width.
- **Headers tab:** the headers as sent, including DKIM-Signature and
  List-Unsubscribe.
- **Recipients tab:** per-recipient status from `email_recipients`.
- **API object tab:** the `GET /v1/emails/:id` response.
- **Aside:** id, tag, provider, API key, created, body retention; *All 14
  fields* adds provider message id, reply-to, idempotency key, sent time,
  size and attachments.

**Actions.** *Send again* (creates a new email with the same content; ROADMAP
§6 calls it *Resend*, see decision D9), *Cancel* while scheduled, *Copy as
cURL*. When the retention sweeper has removed the stored bodies
(`body_present` false), *Send again* is disabled with a note - there is no
content left to copy, and a send with neither part would be rejected.

**API.** `GET /v1/emails` with filters (gap), `GET /v1/emails/:id`, events
for a subject (gap), content and headers (gap), `POST /v1/emails/:id/cancel`
(gap).

**States.** Body retention expired: preview tab says "Content removed after
30 days by the retention policy. Metadata and events are kept." A message
still queued shows the next attempt time and counts down.

[screens/emails-light.png](screens/emails-light.png) ·
[dark](screens/emails-dark.png) ·
[detail](screens/email-detail-light.png) ·
[detail dark](screens/email-detail-dark.png) ·
[phone](screens/emails-phone-light.png) ·
[detail phone](screens/email-detail-phone-light.png)

### 3.4 Inbound - v0.2 (routing v0.4)

**Purpose.** Prove that nothing pushed to herald is lost, and make processing
failures fixable.

**List.** Status (Received, Processed, Failed, Duplicate), time, from, to,
subject, size, attachments count, source (which ingest token). The sidebar
counter shows failed messages.

**Detail:**

- **Journey:** Authenticated → Stored, 202 sent → Parsed → Routed →
  Notified. The second step is always done if the message exists, which is
  the durability rule made visible: the notice on a failed message is titled
  *Nothing was lost*.
- **Parsed tab:** headers, authentication results (SPF, DKIM, DMARC from
  `Authentication-Results`, v0.4), and a **MIME tree** (proposal P7) drawn as
  a tree, with each part's type, charset or filename, size and mark, and the
  failing part highlighted.
- **Raw MIME tab:** the stored bytes with line numbers, header names
  emphasised, the failing region highlighted and scrolled into view,
  *Byte-identical* badge with the SHA-256, wrap toggle, go to line,
  *Download .eml*.
- **Attachments tab:** name, type, size, download, inline flag.
- **Events tab:** the message's events, including duplicate pushes.
- **Route tab** (v0.4): which rule matched, the action and its result, or
  "No rule matched, stored only".
- **Aside:** id, pusher, size, route, raw retention; *All fields* adds the
  envelope (MAIL FROM, RCPT TO), source token, pusher IP, received time,
  Message-ID and hash.

**Actions.** *Reprocess* (replays from the stored bytes), *Download .eml*,
*Copy as cURL*, *Inbox addresses* (v1.5: lists registered addresses with
Active/Expired status and delete, and creates an expiring random agent inbox
address on a receiving domain with a 1 h/24 h/7 d/30 d TTL and copyable
address plus long-poll hint). Bulk *Reprocess* on a filtered list for after a
parser fix.

**API.** `GET /v1/inbound`, `GET /v1/inbound/:id` (gap), `GET
/v1/inbound/:id/raw`, `POST /v1/inbound/:id/reprocess` (in ROADMAP §4.4),
`POST /v1/inbound/reprocess` (bulk, status filter), attachment download (gap).

[screens/inbound-detail-light.png](screens/inbound-detail-light.png) ·
[raw](screens/inbound-raw-light.png) ·
[dark](screens/inbound-detail-dark.png)

### 3.5 Domains - v0.2 (health v0.5)

**Purpose.** Get a domain verified and keep it that way.

**Layout.** A row of domain chips (mark + name, *receiving* for inbound
domains, *Add domain*) instead of a master list, then the selected domain:

- **Verification card:** a seal with one segment per required record, the
  diagnosis in one sentence (*One DKIM record is missing*), *Check DNS now*,
  *Copy as zone file* (BIND format) and when it last checked.
- **Records list:** purpose first (*Bounce return path*, *DKIM key 3*), type
  and host in mono under it, the value with a copy button, and status per
  record: *Found*, *Not found*, *Differs*. The missing record is highlighted;
  *Differs* shows a found-vs-expected diff (proposal P6), which is the usual
  DMARC or SPF mistake.
- **Sending settings** behind *Edit sending*: default provider (from the
  routing order in §4.3, shown as "request → domain → project → instance"),
  return-path, tracking domain (v0.3).
- **DNS health** (v0.5): a 30-day tick strip of daily checks, drift alerts.

**Actions.** *Add domain*, *Check DNS now*, set default provider, *Delete
domain* (typed confirmation).

**API.** `GET/POST /v1/domains`, `GET /v1/domains/:id/records`, `POST
/v1/domains/:id/verify`, `DELETE /v1/domains/:id` (typed confirmation; refused
with `domain_in_use` while mail from the domain is still in flight); per-record
found values and `PATCH` (gaps).

**States.** A pending domain still sends in Test mode, and the page says so.

[screens/domains-light.png](screens/domains-light.png) ·
[dark](screens/domains-dark.png)

### 3.6 API keys and ingest tokens - v0.2

**Purpose.** Issue, scope and revoke credentials, and see which ones are in
use.

**Layout.** Two tabs on one screen, *API keys* and *Ingest tokens*. Table:
name, prefix + last four, mode (live/test), scopes, created by, last used
(relative, with the IP in the tooltip), status. A key unused for 90 days gets
a quiet "Unused for 90 days" note.

**Actions.** *Create API key* (name, mode, scopes as checkboxes with one-line
explanations, including `providers:override`), shown-once dialog (§2.6),
*Revoke*. Ingest tokens: *Create token* (name, the pusher it is for, with
setup snippets for the Cloudflare Worker, SES Lambda and curl), *Revoke*.

**API.** `GET/POST/DELETE /v1/api-keys`; ingest token CRUD (gap).

### 3.7 Webhooks - v0.2

**Purpose.** Know that the app is receiving events, and recover when it was
not.

**Layout.** Endpoint list (name, URL, event filter, success rate, state),
then the endpoint detail:

- **Header:** state pill (*Active*, *Failing*, *Disabled*), name, URL and the
  event filter as pennant tags.
- **Countdown** when failing: a notice with the time left before the 5-day
  rule disables the endpoint as a 72 px figure ("4 d 21 h"), and a fuse of
  the five days with the remaining time hatched: "herald will switch this
  endpoint off on Dec 13".
- **Last 24 hours:** a tick strip, one tick per 15 minutes (delivered,
  failing, nothing to send), with delivered rate, deliveries waiting and the
  last success in the legend.
- **Deliveries table:** status, event type and object id (two lines), time,
  HTTP code.
- **Delivery inspector:** a retry ladder of all 8 attempts with the backoff
  under each, the next attempt and *Replay now*, then *Response* (status,
  headers, body, timing) and *Request* (Standard Webhooks headers and the JSON
  body).
- Signing secret (*Rotate*, with the 24 h overlap explained in the dialog)
  and endpoint settings are in the endpoint's menu.

**Actions.** *Replay now* (one delivery), *Replay failed* (all failed since a
time, with a preview count), *Send test event*, *Disable* / *Enable*, *Edit*,
*Rotate secret*, *Delete*.

**API.** `GET/POST/DELETE /v1/webhook-endpoints`, `POST
/v1/webhook-endpoints/:id/test`; endpoint detail and update, deliveries,
replay, bulk replay, rotate secret (gaps).

[screens/webhooks-light.png](screens/webhooks-light.png) ·
[dark](screens/webhooks-dark.png)

### 3.8 Suppressions - v0.2

**Purpose.** See who herald will not send to and why, and fix mistakes.

**Layout.** Facets by reason (Hard bounce, Complaint, Soft bounces 3 in 7 d,
Manual, Unsubscribed v0.3), scope (project / instance-wide), search by address
or domain. Columns: address or domain, reason, source (links to the event
that caused it), added, added by.

**Actions.** *Add suppression* (address or domain, reason, notes), *Remove*
(the dialog warns when the reason is a complaint: "Sending to someone who
marked you as spam hurts every sender on this domain."), *Import CSV* with a
preview of rows to add, skip and reject, *Export*. The list takes the §1.5
keyboard map: J/K move the selection, Enter opens *Remove* for the selected
row, / focuses search, R refreshes, C then I copies the row id.

**API.** `GET/POST/DELETE /v1/suppressions`, CSV export with
`GET /v1/suppressions?format=csv`; search and bulk import (gaps).

### 3.9 Templates - v0.2

**Purpose.** Store versioned content that sends refer to by id.

**Layout.** List (name, id, last version, updated, used by). Editor: code on
the left (CodeMirror, HTML and text tabs), live preview on the right with
desktop/mobile width and light/dark client rendering, a variables panel that
lists every `{{variable}}` found with sample values, and a version history.

**Actions.** *Save* (creates a version), *Send test* (to the user's own
address), *Compare versions*, *Copy as cURL* with `template_id` and
`variables`.

**States.** Unknown variables in the template are underlined and listed;
sending with a missing variable is an API error, so the preview shows the same
error.

### 3.10 Providers - v0.2 (health v0.5)

**Purpose.** Configure how mail leaves herald and, from v0.2, how it comes
in ([transports.md](../transports.md)).

**Inbound tab (v0.2).** The inbound sources per receiving domain: push
tokens, the MX listener with the record to publish and its live check, and
from v0.4 provider webhooks and IMAP mailboxes. Each shows its last message
and its state, with a setup snippet.

**Layout.** List of providers (type, name, default for, last success, state).
Detail: credentials as write-only fields (§2.6), send rate, the domains that
use it, a connection test, and in v0.5 a health panel (error rate, degraded
windows) and the failover chain editor per domain.

**Actions.** *Add provider* (SES or SMTP in v0.2; provider APIs and direct
delivery in v0.5), *Add inbound source*, *Test connection*, *Set as
project default*, *Replace credentials*, *Delete* (blocked while a domain
uses it, with the list of domains).

### 3.11 Contacts - v0.3

**Purpose.** The audience: people, their properties and consent.

**Layout.** Table with selectable property columns, filter by property and
topic subscription. Contact detail: properties, subscriptions per topic with
the consent source and time, and a **contact timeline** (events received,
emails sent with status marks, subscription changes).

**Actions.** *Add contact*, *Import CSV* (a three-step wizard: upload, map
columns to properties with type detection, review counts of new, updated and
rejected rows), *Export*, *Unsubscribe from topic*, *Delete contact*.

### 3.12 Segments and topics - v0.3

**Purpose.** Define who a broadcast goes to and what they agreed to receive.

**Layout.** Two tabs. Segments: a filter builder (property conditions, event
conditions such as "opened in last 30 days", AND/OR groups) with a **live
count** that updates as conditions change, and a sample of matching contacts.
Topics: name, description shown on the preference center, default
subscription, subscriber count, double opt-in on or off.

### 3.13 Broadcasts - v0.3

**Purpose.** Send to many people responsibly, without hurting transactional
mail.

**Composer** (drawn): the **audience** first, as a 72 px figure ("17,892
people will get this") with the segment and topic selects and a hatched meter
of *will receive*, *suppressed* and *unsubscribed from the topic*. Then the
**Before sending** checks (proposal P12): a check that needs the user is a
notice with its actions ("This audience is 3.4 times larger than last time",
*Looks right*), the passed ones fit on one line (domain aligned, one-click
unsubscribe, variables resolve, complaint rate). Then **Message** (subject with
variables, preview text, template, from), **When** (send now or schedule as
radio cards, pace per second) and the preview of the first sample contact. An
ink send bar stays at the bottom with the count, the time and the action.

**Progress and results.** While sending: a progress bar, rate, *Pause*,
*Resume*, *Cancel*. After: sent, delivered, bounced, complained, unsubscribed
(and opened/clicked when tracking is on), bounce and complaint rates against
the bulk-sender thresholds, and a link to the emails list filtered to the
broadcast.

[screens/broadcast-light.png](screens/broadcast-light.png) ·
[dark](screens/broadcast-dark.png)

### 3.14 Triggers - v0.3

**Purpose.** One event in, one email out (no workflow builder, per the
not-planned list).

**Layout.** List of rules (event name, filter, delay, template, last fired,
fires in 24 h). Rule editor as a single sentence of fields: "When
`invoice.overdue` arrives and `amount > 0`, wait `3 days`, then send
`invoice-reminder`." Recent firings below, each linking to the email it
created or the reason it did not (suppressed, filtered out).

### 3.15 Routes - v0.4

**Purpose.** Decide what happens to inbound mail.

**Layout.** Ordered rule list (first match wins) with drag handles and
keyboard reordering. Rule: match (recipient, sender, subject, header), action
(webhook, forward, store only, drop). A **test panel** takes a stored inbound
message or pasted raw MIME and shows which rule matches and what the action
would do, without running it.

### 3.16 Analytics - v0.5

**Purpose.** Deliverability over time.

**Layout.** Range and grouping (project, domain, tag, provider, template, topic). Charts:
volume by outcome, delivery rate, bounce rate and complaint rate with the
threshold drawn as a reference line, each with a table view. DMARC reports:
sources sending as the domain, pass/fail by source, alignment. All series
follow the chart rules in system.md §3.4.

### 3.16a Costs - v1.5

**Purpose.** Estimate what the project's own sending providers charge without
leaving herald.

**Layout.** Range switch over `GET /v1/stats?group_by=provider`; provider rows
with messages, share, delivered, an editable USD-per-1,000 rate and the
estimated cost, plus a total row. A hosted-API benchmark field compares the
same message volume against a reference rate. Rates and the benchmark are
browser-local assumptions; no provider bill is claimed and the page says so.

### 3.17 Settings, members and audit - v0.2 to v1.0

- **Project** (v0.2): name, slug, default provider, test-mode behaviour,
  delete project.
- **Members** (v0.2): invite by email with a role, pending invites, change
  role, remove.
- **Security** (v0.2): the user's password (change, which signs out other
  sessions), TOTP 2FA (enroll, confirm, recovery codes, disable), sessions
  with revoke and their sign-in provenance (peer IP and user agent; the
  provenance line is omitted for sessions that predate provenance) — all
  shipped in the sidebar Security dialog until the Settings screen lands;
  SSO via OIDC in v1.0.
- **Retention** (v0.2): raw inbound days, outbound body days, with what the
  sweeper will remove next.
- **Tracking** (v0.3): opens and clicks opt-in, tracking domain.
- **Rate limits** (v0.2): per key and per project, with current usage.
- **Audit log** (v1.0, events-backed from v0.2): who did what, from where,
  filterable, exportable.
- **Personal preferences:** theme, density, time zone. Stored per user via
  `GET|PUT /v1/me/preferences` (v0.2); theme and time zone apply on load, and
  density swaps the row token (`data-density="compact"` sets `--row` to
  `--row-compact`; phones always use the comfortable row).

### 3.18 Sandbox - v0.2

**Purpose.** See what test-mode sends would have delivered.

**Layout.** Visible only in Test mode. A two-pane inbox: the list of test
emails (to, subject, time) and the rendered message with headers. Nothing
here was delivered, and the page says so in its description.

**Actions.** *Clear sandbox* (confirms first; `POST
/v1/emails/clear-sandbox` hard-deletes the test-mode emails, recipients and
idempotency records, and the event log keeps its `email.test` rows as the
audit record), *Open as email* (goes to the email detail with the timeline).

### 3.19 Event log - v0.2 (proposal P4)

**Purpose.** The raw event stream that powers timelines, webhooks and
analytics (ROADMAP §4.5), searchable.

**Layout.** Table of events (type, subject id, summary, actor, time) with a
type filter (`email.*`, `inbound.failed`), a live tail toggle, and the event
JSON in an inspector. Each event links to its subject and to the webhook
deliveries it caused.

---

## 4. Critical flows

### 4.1 First run to first delivered email

1. The operator opens the instance URL. With no users, herald shows *Create
   the owner account* (the first-user bootstrap is the only unauthenticated
   write). herald provisions the default workspace automatically with the
   account; there is no project-creation screen.
2. **Add a sending domain.** One field with the advice to use a subdomain
   (`mail.acme.test`) so the root domain's reputation is separate.
3. **Publish DNS records.** Records with copy buttons and *Copy as zone file*.
   herald checks every 30 s while the step is open and fills the seal; each record moves from
   *Not found* to *Found* (or *Differs* with a diff). The operator can *Finish
   later*; the Overview checklist and a sidebar counter keep the domain in
   view.
4. **Send a test email** to their own address. The email's timeline plays
   inline: queued, sent, delivered. If it bounces or fails, the step shows the
   same explanation as the email detail and a link to it.
5. Overview, with the checklist showing what remains (API key, webhook
   endpoint, inbound).

### 4.2 "Why didn't this email arrive?"

1. Support pastes the recipient's address into `Ctrl K`. The palette shows
   their recent emails with status marks *and* the suppression ("Hard bounce,
   added 2 h ago by em_2xK9fQ7mRw4k").
2. `Enter` on the email. The journey ends on a hatched gules *Bounced* node;
   the notice explains it in one sentence with the SMTP code.
3. The timeline shows two attempts (a temporary failure, then acceptance), *Sent*, the
   bounce with the raw `550 5.1.1` response, the auto-suppression, and a late
   `email.delayed` drawn as recorded but not changing status.
4. Next step from the notice: if the address was mistyped, fix it in the app;
   if the mailbox now exists, *Remove suppression* (with the warning) and
   *Send again*.

Other endings the same screen covers: *Suppressed* (which rule, which event
created it), *Failed* (retries exhausted, every attempt's error, the
provider), *Delayed* (the receiver is deferring, with the next attempt time),
*Sent* with no feedback yet (provider feedback not configured: links to the
provider settings).

### 4.3 Inbound triage

1. The sidebar shows *Inbound 2* with a failure mark. The list is filtered to
   *Failed*.
2. The detail's notice, *Nothing was lost*: "Part 1.2 is in x-mac-ce, a
   charset the parser does not read yet." The journey shows *Stored, 202
   sent* as done and *Parse failed* as the terminal step.
3. *Parsed* tab: the MIME tree highlights part 1.2. *Raw MIME* tab: the raw
   bytes scrolled to that part's headers, with the SHA-256 and the
   *Byte-identical* badge.
4. The operator downloads the `.eml` to attach to a bug report, or, after
   upgrading herald with the fix, presses *Reprocess*. The timeline gains a
   new parse attempt; status moves to *Processed* and the route runs.
5. For many failures after one fix: filter the list to the failure reason and
   *Reprocess all* (shows the count first).

### 4.4 Failing webhook: inspect and replay

1. Overview's *Needs attention* and the sidebar show *Webhooks 1*.
2. Endpoint detail: *Failing*, the countdown to auto-disable (4 d 21 h), the
   24-hour strip turning gules at 16:28, delivered 71.4 %, 37 waiting.
3. Select a failed delivery: the retry ladder shows four attempts at `502`
   and the next one at 19:16:40. *Response* shows the proxy's error body; *Request* shows
   the signed headers and payload to reproduce it locally.
4. The developer fixes the endpoint and presses *Send test event*: it returns
   `200` and the state returns to *Active*.
5. *Replay failed* with the window "since failing started" shows the count
   (37) and runs. Consumers dedupe on `webhook-id`, which the dialog reminds
   them of.

### 4.5 Broadcast: compose, send, results

1. *New broadcast*: pick template and topic; the subject inherits from the
   template with variables highlighted.
2. Pick a segment: the audience figure and meter split it into *will
   receive*, *suppressed* and *unsubscribed* before anything is sent.
3. Set from, reply-to, *Send now* or *Schedule*, and pace. The pace is shown
   against the provider's rate so transactional mail keeps headroom.
4. *Before sending*: every check must pass or be explicitly confirmed. *Send
   test email* sends the rendered first recipient's version to the user.
5. *Schedule broadcast* (or *Send broadcast*): a confirm dialog repeats the
   recipient count and the topic.
6. Progress view, with *Pause* that takes effect within one batch.
7. Results: outcomes, rates against thresholds, unsubscribes by topic, and the
   filtered emails list for every number.

---

## 5. Proposals beyond the roadmap

Everything here is a suggestion. None of it is in ROADMAP.md today; each can
be dropped without affecting the rest of the design.

| # | Proposal | Why | Cost |
|---|---|---|---|
| P1 | **Shape-coded status marks** (system.md §4) | Status readable in monochrome, print and for colour-blind users; one vocabulary for every object | One component |
| P2 | **"Why it did not arrive" explanation** on email detail, and the equivalent on inbound and webhooks | Turns the most common support question into one screen; rules come straight from §4.2 and §4.7 | Rule table over events, no new data |
| P3 | **API mirror**: *Copy as cURL*, *Show the API calls this step makes* | Keeps the "every action is an API call" rule visible and teaches the API | Small; requests are already built client-side |
| P4 | **Event log screen** over `GET /v1/events` | The event table is the source of truth (§4.5); developers want to tail it | One list screen + endpoint |
| P5 | **Live arrivals bar** instead of rows jumping in | Lists stay readable while mail flows | Needs the event stream |
| P6 | **DNS found-vs-expected diff**, *Copy as zone file*, per-record polling | The usual DNS mistakes are near misses; showing the difference ends the guessing | Verify endpoint returns found values |
| P7 | **MIME tree and raw viewer** with the failing part highlighted | Makes inbound failures fixable without downloading the message | Parser already walks the tree |
| P8 | **Instance health in the sidebar footer** (workers, queue, version) | Self-hosters are also the operators; a stuck worker should be visible everywhere | One endpoint |
| P9 | **Test-mode hatch band** | Test data is never mistaken for live data, including in screenshots | CSS |
| P10 | **Neutral-baseline charts** (delivered in grey) | The exceptions are what an operator looks for | None |
| P11 | **Density setting** (compact / comfortable) | Power users and touch users | Token swap |
| P12 | **Pre-send check list** for broadcasts with explicit *Confirm* on warnings | Makes the v0.3 guardrails visible and auditable before the send | Built on the guardrail checks |
| P13 | **One query syntax** for palette and list filters (§1.4) | Same string, same URL, learnable once | Parser on the client; API filters needed anyway |
| P14 | **Auto-disable countdown** on failing endpoints | The 5-day rule becomes a date people can act on | Computed from existing data |
| P15 | **Ids in more places**: `msg_` webhook ids, provider ids, Message-ID all resolve in the palette | Support tickets quote whatever id the customer has | Search endpoint |

---

## 6. Decisions for the owner

| # | Decision | Proposal in this design |
|---|---|---|
| D1 | **Event names not in the §9 catalog.** The timeline uses `email.attempted` (one per provider handoff attempt), `inbound.stored` (raw committed, 202 sent) and `inbound.duplicate` (dedupe hit). | Resolved for v0.1: all three are cataloged. `email.attempted` marks the worker claim; the outcome event carries the provider error. |
| D2 | **Message status with several recipients.** `email_recipients` has per-recipient status; the list shows one status per email. | Show the least successful recipient's status, plus "1 of 3" in the row, and per-recipient status on the Recipients tab. |
| D3 | **Wordmark in `assets/logo.svg` is live text.** It clips or changes font when Inter is not installed (seen while rendering). | Outline the wordmark to paths in `assets/logo.svg` and `assets/logo-dark.svg`. The app composes glyph + text until then. |
| D4 | **Fonts:** Inter + IBM Plex Mono, self-hosted (about 78 KB for latin on first load, 190 KB with latin-ext). | Keep them; Inter is already the wordmark face. Fallback is the system stack. |
| D5 | **Timeline order:** oldest first on detail pages (reads as a story); lists newest first. | As proposed. |
| D6 | **Charts draw delivered mail in grey,** not green. | As proposed (system.md §3.4). |
| D7 | **Navigation shows only shipped screens,** no "coming soon". | As proposed. |
| D8 | **Purpure (violet) for complaints** as a sixth tincture. | As proposed; complaint is a reputation event, not a bounce. |
| D9 | **"Resend" as an action label** (ROADMAP §6 wording) reads as the name of another product. | Rename to *Send again*, as the prototype does. |
| D10 | **Role permissions** (§2.9) are not defined in ROADMAP. | Adopt the table in §2.9 or adjust it. |
| D11 | **Live updates** need a push channel. | One SSE stream of project events (`GET /v1/events/stream`), no WebSockets. |
| D12 | **Visual direction: heraldry for mail.** Status as heraldic tinctures with Petra Sancta hatching, the trumpet's call as an ordered dither, one device per screen (system.md §1, §5). | Adopt. The tincture names stay in code and docs; the UI says *Delivered*, *Bounced*. |

---

## 7. API gaps

The UI needs these and [docs/api.md](../api.md) (v0.1) does not have them yet.
Each is a public endpoint, usable from code, so the UI stays an ordinary API
client.

| Need | Proposed call | Used by |
|---|---|---|
| List filters beyond v0.1 | `GET /v1/emails?from=&domain=&provider=&api_key_id=&subject=&id=`; `/v1/inbound` has `status`, `from`, `to`, `subject`, `after`, `before`, `q` (v0.1 already had `status`, `to`, `tag`, `q`, `after`, `before`) | Lists, palette, overview links |
| Events of one subject | `GET /v1/events?subject_id=em_…` | Timelines |
| Email content and headers | `GET /v1/emails/:id?include=html,text,headers` | Preview and headers tabs |
| Cancel scheduled email | `POST /v1/emails/:id/cancel` | Email detail |
| Inbound detail | `GET /v1/inbound/:id` (parsed metadata, MIME tree, auth results) | Inbound detail |
| Reprocess | `POST /v1/inbound/:id/reprocess` (in ROADMAP §4.4); bulk `POST /v1/inbound/reprocess` with a status filter (oldest first, 100 per call) | Inbound detail and list |
| Attachments | `GET /v1/inbound/:id/attachments/:attachment_id` | Attachments tab |
| Ingest tokens | `GET/POST/DELETE /v1/ingest-tokens` | API keys screen |
| Webhook endpoint detail and edit | `GET/PATCH /v1/webhook-endpoints/:id` | Webhooks |
| Rotate secret | `POST /v1/webhook-endpoints/:id/rotate-secret` | Webhooks |
| DNS check results | `GET /v1/domains/:id/records` returning `found` values and per-record state | Domains, onboarding |
| Domain edit and delete | `PATCH/DELETE /v1/domains/:id` | Domains |
| Suppression search and import | `GET /v1/suppressions?q=`, `POST /v1/suppressions/import` (both shipped; the dashboard converts CSV rows to import entries) | Suppressions |
| Stats | `GET /v1/stats?range=&group_by=&domain=&tag=` (aggregated from events) | Overview, analytics |
| Search | `GET /v1/search?q=` across resources, with id-prefix detection | Palette |
| Instance health | `GET /v1/instance/health` exists (workers, queue depth, oldest job, version) | Sidebar footer, overview |
| Session and projects | `GET /v1/me`, `GET/POST /v1/projects`; members and invites shipped in v0.2 as `GET/PATCH/DELETE /v1/members`, `GET/POST/DELETE /v1/invites`, `POST /v1/invites/accept` | Shell, switcher, settings |

---

## 8. Prototype and renders

`docs/design/prototype/` is plain HTML, CSS and a little JavaScript. Open
[prototype/index.html](prototype/index.html) from disk; no server and no build.

- Theme: the moon/sun button in the topbar, or `?theme=dark`.
- Test mode: the *Test* segment, or `?mode=test`.
- Command palette: `Ctrl K`, or `?palette=1`.
- Tabs: click, or `?tab=raw` on the inbound page.
- Keys: `G` + letter, `J`/`K`/`Enter` in the emails table.

Renders are produced by [render.sh](render.sh) (headless Chrome, 2x, the
system sheet 1x) at 1440 px wide, tall enough for the whole page, and 390 px
for the phone views, in light and dark:

| Screen | Light | Dark |
|---|---|---|
| Overview | [overview-light](screens/overview-light.png) | [overview-dark](screens/overview-dark.png) |
| Command palette | [palette-light](screens/palette-light.png) | [palette-dark](screens/palette-dark.png) |
| Email log | [emails-light](screens/emails-light.png) | [emails-dark](screens/emails-dark.png) |
| Email detail | [email-detail-light](screens/email-detail-light.png) | [email-detail-dark](screens/email-detail-dark.png) |
| Inbound detail | [inbound-detail-light](screens/inbound-detail-light.png) | [inbound-detail-dark](screens/inbound-detail-dark.png) |
| Inbound raw MIME | [inbound-raw-light](screens/inbound-raw-light.png) | [inbound-raw-dark](screens/inbound-raw-dark.png) |
| Domains and DNS | [domains-light](screens/domains-light.png) | [domains-dark](screens/domains-dark.png) |
| Webhooks and deliveries | [webhooks-light](screens/webhooks-light.png) | [webhooks-dark](screens/webhooks-dark.png) |
| Onboarding, DNS step | [onboarding-light](screens/onboarding-light.png) | [onboarding-dark](screens/onboarding-dark.png) |
| Broadcast composer | [broadcast-light](screens/broadcast-light.png) | [broadcast-dark](screens/broadcast-dark.png) |
| Design system sheet | [system-light](screens/system-light.png) | [system-dark](screens/system-dark.png) |
| Overview, phone | [overview-phone-light](screens/overview-phone-light.png) | [overview-phone-dark](screens/overview-phone-dark.png) |
| Email log, phone | [emails-phone-light](screens/emails-phone-light.png) | [emails-phone-dark](screens/emails-phone-dark.png) |
| Email detail, phone | [email-detail-phone-light](screens/email-detail-phone-light.png) | [email-detail-phone-dark](screens/email-detail-phone-dark.png) |

The prototype is a design artefact, not the start of the app: the React app
rebuilds these screens from shadcn/ui components and the tokens in
system.md. Nothing in `prototype/` is shipped.
