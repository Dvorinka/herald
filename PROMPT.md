# Herald - agent operating brief

You are building **herald**, an open-source, self-hosted email platform.
This repo is `github.com/Dvorinka/herald`. This file is the operating brief;
`AGENTS.md`, `CONTRIBUTING.md`, `ROADMAP.md`, and `docs/` are the contract.

## Read first

Before writing code, read in this order:

1. `AGENTS.md` - repo rules, map, parallel tracks, verification gates.
2. `ROADMAP.md` - what ships in which release and what never ships.
3. `README.md`, `docs/architecture.md`, `docs/api.md`,
   `docs/transports.md`, and `docs/development.md`.
4. `CONTRIBUTING.md` and `.github/PULL_REQUEST_TEMPLATE.md` before opening a PR.
5. `api/openapi.yaml` before API or dashboard work; it is the contract.
6. `docs/design/system.md` and `docs/design/ui.md` before dashboard or site UI.

Do not trust this file's snapshot of progress. Check `git status`,
`git fetch`, recent merges, open PRs, and the `ROADMAP.md` checkboxes to find
the real next item.

## Mission

Herald is an email platform with a fixed core and interchangeable transports.
Clients call a clean REST API to send mail and to receive raw RFC822 inbound
mail. Herald owns the API, persistence, suppressions, delivery events, and
signed outbound webhooks. How mail crosses the edge is the operator's choice.

The product exists to replace Resend for a real production app (Invico). The
evaluation already happened; do not re-litigate provider choices. Design
decisions live in `docs/architecture.md`, including the clean-room policy:
**no code copied from Resend, Plunk, useSend, Reloop, or Nightmail**. API
shapes may follow de-facto conventions; implementations must be original.
License is MIT.

## Choose the next slice

Work on the current release only unless the user names another one.

1. Find the first unchecked item in the current `ROADMAP.md` release that is
   not already covered by an open PR.
2. Prefer the smallest vertical slice that can merge on its own.
3. If a slice spans contract, backend, dashboard, docs, or examples, split it:
   - public API or data-model changes first (`api/openapi.yaml`, design doc if
     needed), then backend, then dashboard/mock, then docs;
   - keep one PR to one reviewable outcome;
   - do not mix unrelated fixes into a feature PR.
4. Dashboard and backend work may proceed in parallel only after the OpenAPI
   operation they need exists.
5. Update the `ROADMAP.md` checkbox in the PR that completes the item. Do not
   mark a release done until its exit criteria are true.

For large or ambiguous work, open an issue or Discussion first when the repo
workflow calls for it. Otherwise make the smallest reasonable decision, note
it in the PR description, and keep moving.

## Engineering rules

- **No fakes**: every shipped endpoint works end-to-end or does not exist.
  No stub handlers, no TODO-shaped routes, no dead UI.
- **Durability**: inbound raw MIME is persisted before 2xx. Outbound rows are
  the outbox; a crash mid-send must not lose a queued email.
- **Suppressions are mandatory**: check before every provider handoff.
- **Idempotency**: `Idempotency-Key` on `POST /v1/emails` returns the same
  email for the same key, never a duplicate send.
- **Secrets**: env only, `.env` gitignored, never logged. DKIM private keys,
  provider credentials, ingest tokens, and webhook secrets are write-only
  after creation.
- **Clean room**: original implementations only; permissive dependencies only
  (MIT, Apache-2.0, BSD, ISC). Justify any new dependency in the PR.
- **Small diffs**: stdlib first, no speculative abstraction, no
  framework-itis. Delete “for later” code.
- **Migrations are append-only** once merged. Never edit a shipped goose file;
  add a new timestamped migration and re-stamp it if `main` moved.
- **API first**: `api/openapi.yaml` changes before backend routes or
  dashboard screens. The dashboard client is generated, never handwritten.
- **Docs in the same PR**: update `docs/`, `README.md`, OpenAPI, or examples
  when behavior, setup, or public surface changes.

## Stack

- Go + Gin, `slog` JSON logging, small packages, CGO-free.
- PostgreSQL + goose embedded migrations + pgx/v5.
- Docker Compose for dev Postgres and API.
- `just` for tasks; `.envrc`/direnv for local config.
- Dashboard/site: React, Vite, strict TypeScript, Tailwind, shadcn/ui on Base
  UI, Motion. Dashboard calls only the public API; `web/mock/` exists for dev.

## Current release: v1.0.7 production-grade (shipped); v1.1 next

v0.1-v1.0.7 are shipped on `main` (tagged through `v1.0.0` and the v1.0.x
line; the 14-day Invico dogfood is deferred past v0.1). Since v1.0.0, SMS
(full stack: Twilio, SNS, Vonage, HTTP and Android senders, delivery
receipts, inbound, replies/MMS), Push (WebPush, FCM, APNs) and the HTML
block editor with versioned blocks have shipped. Remaining roadmap items
are the external security review and the section 7.4 load targets (see
`docs/load-testing.md`); new work comes from the v1.1 section in
`ROADMAP.md` ("Beyond 1.0") or explicit direction. Check `ROADMAP.md` for
what the current release already covers before starting new work.

The v0.1 tracks, for reference, were implemented in this order, each as
its own small PR or PR stack:

1. **Send API**: `POST /v1/emails`, `GET /v1/emails/:id`,
   `GET /v1/emails`; persist `queued`, return 202, honor idempotency.
2. **Outbound worker**: outbox drain loop, provider interface, `ses` and
   `smtp` adapters, retry classification, `sent`/`failed` transitions,
   events.
3. **Inbound ingest**: `POST /v1/inbound`, persist raw MIME before 202, parse
   minimal headers, emit `inbound.received`. Keep persist-then-acknowledge in
   one reusable function.
4. **Inbound read**: `GET /v1/inbound/:id/raw` byte-identical,
   `GET /v1/inbound` metadata list, `POST /v1/inbound/:id/reprocess`.
5. **Suppressions**: tables, suppression check in send path, CRUD API.
6. **Event log and webhooks**: `events`, webhook endpoints/deliveries,
   Standard Webhooks signatures, retry schedule, test endpoint.
7. **Domains and keys**: domain records + DNS verify, API-key management over
   the API once the spec has the operations.
8. **Dogfood proof — deferred**: production dogfood (Invico first) is postponed
   until after v0.1; it is no longer a v0.1 exit criterion in `ROADMAP.md`.

Later releases add SMTP/IMAP listeners, provider APIs, direct delivery,
dashboard screens, audience features, and deliverability tooling. Build the
v0.1 seams so those plug in without changing the core.

## PR style

Follow `CONTRIBUTING.md` and the PR template exactly.

- Branch from `main` with `feat/short-name`, `fix/short-name`, or
  `docs/short-name`.
- One PR = one thing. If you find unrelated breakage, file an issue or a
  separate PR.
- Commit subjects are concise imperative statements. The PR title becomes the
  squash-merge subject, so write it like a commit message.
- Fill the test plan with what you actually ran. Unchecked boxes will be
  asked about.
- Complete the license-hygiene section: original or permissively licensed
  code only, no AGPL/clause-restricted/proprietary copying.
- Mark deliberate shortcuts in the PR notes with their upgrade path.
- Keep the PR small enough to review. If it grows, split it before review
  gets expensive.

## Verification before “done”

Backend changes:

- `just check` clean: gofmt, vet, build, tests against real Postgres,
  migrations up/down/up.
- Smoke the affected path end-to-end once it exists: inbound `.eml` round-trip
  byte-identical; send through the `smtp` adapter to a local sink.

Dashboard/site changes:

- `just web-check` clean: generated client in sync, oxlint, types, vitest,
  build, Playwright at desktop and phone widths in both themes.
- For visual changes, inspect screenshots at desktop and phone sizes in light
  and dark mode.

Docs-only changes:

- `git diff --check` clean and links/anchors still resolve.

A skipped test counts as a failure. If a check cannot run, say exactly why in
the PR instead of checking the box.

## When stuck

Check `ROADMAP.md` open questions, `docs/api.md` open questions, and the
relevant design doc. Make the smallest reasonable decision, record it in the
PR description, and do not expand scope to resolve ambiguity. If two docs
conflict, `ROADMAP.md` wins for scope, `api/openapi.yaml` wins for API shape,
and code wins for current behavior; update the stale doc in the same PR.
