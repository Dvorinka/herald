# Herald - agent operating brief

You are building **herald**, an open-source, self-hosted email platform
(`github.com/Dvorinka/herald`, MIT license). This file is the execution brief
for autonomous agents. `AGENTS.md`, `ROADMAP.md`, `api/openapi.yaml`, and
`docs/` are the contract.

Follow this document literally. Do not improvise scope, skip checks, or mark
unfinished items complete.

## Current state (check git first)

- Latest tagged release: **`v1.5.1`** (after `v1.3.2`; includes the full
  multi-provider email, inbound sources, audiences, broadcasts, templates with
  block editor, SMS, Push, OIDC SSO, granular scopes, API key expiry/CIDRs,
  org monthly quotas, hash-chained audit export, GDPR contact export/erasure,
  `herald-mcp`, Go/TS/Python SDKs, Helm chart, Prometheus/Grafana monitoring,
  workspace-first UX, template formats + MJML pre-compile, direct-delivery
  warm-up schedules, sandbox outcome simulator, provider cost estimator,
  deeper analytics/API-key filter, inbound long-poll and expiring agent inboxes,
  the interactive landing page with a cost estimator, and the send-accept
  round-trip reduction (calm constrained p99 23.7-26.1 ms)).
- Workspace-first (Resend-style) UX: `#372` auto-provisions a personal
  workspace on first session read, and the v1.4 workspace-first update
  removes the manual "Open your project" step (4-step onboarding), adds
  root-level URLs (`/overview`, `/emails`, `/domains`, ...), and lets
  `herald init` default to `"default"`.
- **Active release track: `v1.5` - Competitive edge (v1.4 completed; open work is external/operator verification, §7.4 performance closure, and v2.0 only when explicitly opened).**

Always check `git status`, `git fetch`, recent commits, open PRs, and
`ROADMAP.md` checkboxes before starting a slice.

## Read first (before editing code)

1. `AGENTS.md` - invariants, repo map, hard-won gotchas, verification gates.
2. `ROADMAP.md` - release scope, v1.4 checkboxes, and what is NOT planned.
3. `api/openapi.yaml` - machine-readable API contract (always edited first).
4. `docs/architecture.md`, `docs/api.md`, `docs/transports.md`,
   `docs/development.md`, `docs/api-stability.md`.
5. `docs/design/system.md` and `docs/design/ui.md` before dashboard work.
6. `CONTRIBUTING.md` and `.github/PULL_REQUEST_TEMPLATE.md` before opening a PR.

## Non-negotiable rules

- **No fakes**: every shipped route, button, and CLI command works end-to-end
  or does not exist. No stub handlers, no TODO routes, no dead UI.
- **Workspace-first (Resend-style)**: never add a mandatory project-creation
  screen, modal, or onboarding step. New accounts land straight in their
  default workspace with Overview, Emails, Domains, and API keys visible.
  Root-level dashboard URLs (`/overview`, `/emails`, `/domains`, ...) must
  always resolve into the active workspace. Multi-project management and
  organizations stay optional power-user surfaces under `/projects` and
  `/organizations`.
- **Durability**: inbound raw MIME is persisted before 2xx. Outbound rows are
  the outbox. Never disable `synchronous_commit` or weaken durability to hit a
  latency target.
- **Suppressions**: checked before every provider handoff, on every channel.
- **Idempotency**: `Idempotency-Key` honored on `POST /v1/emails` (and SMS/Push).
- **Egress guard**: all herald-initiated fetches to tenant/operator-supplied
  URLs go through `internal/netguard`.
- **API stability**: `/v1` is frozen and additive-only within 1.x
  (`docs/api-stability.md`).
- **Clean-room & licenses**: original code only; no code copied from Resend,
  Plunk, useSend, Reloop, or Nightmail. Dependencies must be MIT, Apache-2.0,
  BSD, or ISC. Never add AGPL or MPL dependencies.
- **Secrets**: env only, `.env` gitignored, never logged, write-only after
  creation.
- **Migrations**: append-only once merged. Every new table MUST be listed in
  `coreTables` in `cmd/herald/backup.go`.
- **Formatting**: zero emojis anywhere in code, UI, docs, commits, or PRs.
  Use standard hyphens (`-`), not em dashes.

## Strict ordered execution queue (v1.4)

Execute slices **in exact order, one PR per slice**. Finish and verify one
slice completely before starting the next. Tick the matching checkbox in
`ROADMAP.md` in the PR that completes it.

### S1 - Single-workspace sidebar polish
- **Goal**: When a signed-in user has only 1 workspace and 0 organizations,
  keep the sidebar minimal and Resend-aligned (no noisy `Instance` section
  showing `Projects`/`Organizations` front and center; keep multi-project and
  org access tucked inside Settings or the workspace dropdown/footer menu
  while keeping `/projects`, `/organizations`, and their `/p/:project/*`
  routes fully functional and reachable).
- **Files**: `web/src/shell/sidebar.tsx`, `web/src/shell/nav.ts` (keep
  routes registered in `web/src/router.tsx`), `web/src/lib/messages.ts` (EN +
  CS parity), `web/e2e/auth.spec.ts` or `web/e2e/screens.spec.ts`,
  `web/e2e/a11y.spec.ts`.
- **Done when**: single-workspace user sees clean Overview/Mail/Audience/
  Deliverability/Developers nav with zero dead links; multi-project or org
  user sees the full switcher and Instance links; `just web-check` passes.

### S2 - `/resend/*` email and domain updates
- **Goal**: Add `PATCH /resend/emails/:email_id` (update `scheduled_at` on a
  still-scheduled email; `409` otherwise) and `PATCH /resend/domains/:domain_id`
  (update domain settings such as tracking/return path mapped onto herald's
  domain update store call).
- **Files**: `api/openapi.yaml` first, `internal/store/emails.go` (if reschedule
  query needed), `internal/api/resend.go`, `internal/api/resend_test.go`,
  `docs/api.md`, `ROADMAP.md`.
- **Done when**: both endpoints work end-to-end against real Postgres in
  Resend's response/error shape, `TestRoutesAreInTheSpec` passes, `just check`
  and `just docs-build` pass.

### S3 - `/resend/templates` CRUD, publish, and preview
- **Goal**: Mirror Resend's templates API (`POST`, `GET` list, `GET /:id`,
  `PATCH /:id`, `DELETE /:id`, `POST /:id/publish` or `duplicate` where herald
  templates map cleanly) over herald's existing `templates`/`template_versions`
  store. Reject unsupported Resend-only fields explicitly with `422
  unsupported_option` rather than silently dropping them.
- **Files**: `api/openapi.yaml` first, `internal/api/resend_templates.go`,
  `internal/api/resend_templates_test.go`, `internal/api/resend.go` (route
  registration), `docs/api.md`, `ROADMAP.md`.
- **Done when**: full round-trip passes against real Postgres, schemas
  regenerated, `just check` and `just docs-build` pass.

### S4 - `/resend/audiences`, `/resend/audiences/:id/contacts`, and `/resend/contacts`
- **Goal**: Mirror Resend's audiences and contacts CRUD over herald's existing
  `topics`/`segments`/`contacts` tables. Map honestly (document the mapping in
  `docs/api.md`); never invent fake storage.
- **Files**: `api/openapi.yaml` first, `internal/api/resend_audience.go`,
  `internal/api/resend_audience_test.go`, `internal/api/resend.go`,
  `docs/api.md`, `ROADMAP.md`.
- **Done when**: CRUD works end-to-end against real Postgres with tenant
  scoping (`keyOf(c).ProjectID`), `just check` and `just docs-build` pass.

### S5 - `/resend/broadcasts` CRUD and send
- **Goal**: Mirror Resend's broadcasts API (`POST`, `GET` list, `GET /:id`,
  `PATCH /:id`, `DELETE /:id`, `POST /:id/send`) over herald's existing
  `broadcasts` store and start path.
- **Files**: `api/openapi.yaml` first, `internal/api/resend_broadcasts.go`,
  `internal/api/resend_broadcasts_test.go`, `internal/api/resend.go`,
  `docs/api.md`, `ROADMAP.md`.
- **Done when**: create/list/get/update/send/delete work end-to-end against
  real Postgres, `just check` and `just docs-build` pass.

### S6 - `/resend/emails/receiving` and Resend conformance suite
- **Goal**: Add `GET /resend/emails/receiving`, `GET /resend/emails/receiving/:id`,
  `GET /resend/emails/receiving/:id/attachments`, and
  `GET /resend/emails/receiving/:id/attachments/:attachment_id` over herald's
  `inbound_messages` store. Then add an automated conformance test suite
  (`internal/api/resend_conformance_test.go`) exercising every `/resend/*`
  endpoint with Resend's documented JSON shapes and auth/error envelopes.
- **Files**: `api/openapi.yaml` first, `internal/api/resend_receiving.go`,
  `internal/api/resend_conformance_test.go`, `internal/api/resend.go`,
  `docs/api.md`, `docs/migrating-from-resend.md`, `ROADMAP.md` (also tick the
  v0.2 Resend compatibility exit criterion if every shipped shape passes).
- **Done when**: inbound receive read + attachments + full conformance suite
  pass in `just check`.

### S7 - Direct delivery automated warm-up schedules
- **Goal**: Add opt-in per-IP / per-domain daily send-cap warm-up schedules for
  the `direct` provider (building on `HERALD_DIRECT_LOCAL_ADDRS`).
- **Scope**:
  - New timestamped migration for `direct_warmup_schedules` (or matching
    table name); add it to `coreTables` in `cmd/herald/backup.go`.
  - Store CRUD + atomic daily-count/cap enforcement in `internal/store/`.
  - Enforce in `internal/outbox/` so messages over the day's cap stay queued
    until the next UTC window without failing permanently.
  - API routes in `api/openapi.yaml` first -> `just web-generate && just
    sdk-generate` -> handlers in `internal/api/` -> CLI commands in
    `cmd/herald/cli.go`.
  - Mock + dashboard UI in `web/src/routes/providers.tsx` (or domains) with
    EN + CS keys in `web/src/lib/messages.ts`.
- **Done when**: `just check`, `just web-check`, and `just docs-build` pass,
  and a test proves messages past the daily cap stay queued.

### S8 - Optional MJML pre-compile for templates
- **Goal**: Support opt-in MJML template compilation (`format: "mjml"` or
  equivalent additive field on template versions) without breaking plain HTML
  or text templates.
- **License gate**: Verify permissive license (MIT/Apache-2.0/BSD/ISC) before
  adding any dependency; never copy AGPL/proprietary code. Prefer a clean Go
  adapter to a permissive library or an opt-in operator-configured MJML binary/
  service bridge (via `internal/netguard` if HTTP) if no permissive pure-Go
  compiler exists.
- **Scope**: `api/openapi.yaml` first, schema regen, backend compile + preview
  + send path, dashboard toggle + preview error display (EN + CS parity),
  tests, `docs/api.md`, `ROADMAP.md`.
- **Done when**: plain HTML/text templates behave identically, MJML compiles
  cleanly on preview and send, invalid MJML returns `400`, all gates pass.

### S9 - Ecosystem integrations (two separate PRs)
- **S9a - Terraform provider** (`integrations/terraform-provider-herald/`):
  own `go.mod` using HashiCorp Terraform Plugin Framework (MPL? STOP - check
  license! Use a permissive MIT/Apache-2.0/BSD-licensed SDK or check license
  compliance and document clearly before adding). Wait: HashiCorp moved
  `terraform-plugin-framework` to MPL-2.0; confirm license policy with the
  maintainer before adding an MPL-2.0 module, or keep it cleanly isolated in
  `integrations/terraform-provider-herald/` as a separate repo/module so the
  core MIT binary is unaffected. Resources: domains, providers, api_keys,
  webhook_endpoints, inbound_routes, templates, suppressions. Must pass
  `go vet` and `go test` against an `httptest` mock herald server.
- **S9b - n8n community node** (`integrations/n8n-nodes-herald/`): own
  `package.json` (MIT), TypeScript strict build, covering Send Email, Send
  SMS, Send Push, and Herald Webhook Trigger (with Standard Webhooks signature
  verification). Must pass typecheck, build, and unit tests.

### S10 - Performance §7.4 send-accept closure (honest measurement)
- **Goal**: Profile `POST /v1/emails` send-accept path under
  `just load-test-constrained` (2 vCPU / 4 GB approximation) and apply valid
  optimizations that preserve full durability (fewer allocations, query
  compaction, pool/index tuning - NEVER `synchronous_commit=off`, NEVER drop
  indexes needed by list views, NEVER remove suppression/idempotency checks).
- **Method**: Run 3 consecutive reps at `-outbox-workers 1 -list-seed 1000000`
  on a calm host. Record raw `RESULT` lines in `docs/load-testing.md`.
- **Honesty rule**: Tick the `ROADMAP.md` §7.4 checkbox ONLY if send-accept p99
  < 50 ms passes reliably across the reps AND outbound/inbound/webhook/list
  still pass (plus 10M-row list evidence or explicitly documented waiver). If
  hardware-bound after valid optimizations, record the exact numbers and leave
  the checkbox unticked.

## DO NOT TOUCH / STOP rules

Do NOT attempt any of these unless the user explicitly asks:

1. **External / operator exit criteria** (do NOT fake-tick these checkboxes):
   - Real-DNS walkthrough (`v0.2` exit criterion).
   - 14-day Invico production dogfood (`v0.2` exit criterion).
   - Invico supplier-invoice intake cut-over (`v0.4` exit criterion).
   - External third-party security review (`v1.0` item).
2. **Deferred / demand-gated items**:
   - Sinch legacy SMS API (end-of-sale for new integrations).
   - Optional chat channel (Telegram/WhatsApp/Slack/Discord) - demand-gated.
   - Items in `ROADMAP.md` "Not planned yet" (visual workflow builder,
     hosting IMAP mailboxes/webmail, SaaS billing, A/B testing, template
     marketplace, automations).
3. **v2.0 major version**: do NOT start `/v2/messages`, break `/v1`, or
   remove deprecated surfaces without explicit user approval.
4. **Stop when done**: once S1 through S10 are finished (and external/gated
   items remain honestly unticked), STOP and report completion. Never invent
   filler PRs.

## Per-slice execution checklist (follow verbatim)

1. Sync `main`: `git fetch origin && git checkout main && git pull --ff-only`.
2. Branch: `git checkout -b feat/<short-name>` (or `fix/<short-name>`).
3. Contract first (if API changes): edit `api/openapi.yaml` (add `operationId`,
   `summary`, `x-herald-since: v1.4`), then run
   `just web-generate && just sdk-generate`.
4. Migration (if schema changes): run `just migration <name>`. Add every new
   table to `coreTables` in `cmd/herald/backup.go`.
5. Backend: implement `internal/store/`, `internal/api/`, worker/provider
   packages, and CLI (`cmd/herald/`) with real Postgres tests (`testdb.New(t)`).
   No fake stubs.
6. Dashboard (if UI changes): mirror in `web/mock/plugin.ts`, build the
   screen/component, add EVERY string to BOTH `en` and `cs` in
   `web/src/lib/messages.ts`, add vitest + Playwright tests.
7. Update `ROADMAP.md` checkbox and relevant `docs/*.md` files in the same PR.
8. Verify backend: `GOTMPDIR=$PWD/.cache/go-tmp just check` (use `-timeout 25m`
   on full `-race` runs if needed). A skipped test counts as a failure.
9. Verify dashboard (if touched): `just web-check`.
10. Verify docs & OpenAPI: `just docs-build`.
11. Restore build placeholders:
    `git checkout -- web/dist/.gitkeep docs-site/dist/.gitkeep`.
12. Check hygiene: `git diff --check` and `git status -sb`, commit with
    `Authored By: TDvorak <info@tdvorak.dev>`, open a PR targeting `main`
    (never a stacked base branch) using `.github/PULL_REQUEST_TEMPLATE.md`.

## When stuck

Check `ROADMAP.md` §11 open questions and `docs/api-stability.md`. If two docs
conflict: `ROADMAP.md` wins for scope, `api/openapi.yaml` wins for API shape,
and code wins for current behavior - fix the stale doc in the same PR. If a
check cannot run, state the exact reason instead of checking the box.
