# API stability — what v1.0 promises

Herald is self-hosted: operators pin a binary version and build against its
API. This page is the public stability guarantee for the v1 line (1.x). It
states only what the code and contract already support today — the spec in
[`api/openapi.yaml`](../api/openapi.yaml), the error shape in
`internal/api/middleware.go`, the test guardrails in
`internal/api/spec_test.go`, and the release tooling in
`.github/workflows/release.yml` + `.goreleaser.yaml`.

The machine-readable contract is the OpenAPI document. A running herald
serves it unauthenticated at `/openapi.json`; point tooling at the version
you are upgrading *to* and diff it against the version you run. The prose
reference is [api.md](api.md).

## The guarantee

`/v1` is frozen within the v1 line. Changes to existing `/v1` operations are
**additive only**:

- new operations (new path/method pairs) may be added;
- new **optional** request fields and query parameters may be added — omitting
  them keeps the old behavior;
- new response fields may be added — clients must ignore fields they do not
  know;
- new enum values may be added, with the caution below;
- new error `code`s may appear for failures that previously had none.

Within v1 herald will not, for an existing `/v1` operation:

- remove or rename a path, operation, field, header, or enum value;
- change a field's type, or make a previously optional request field required;
- change the meaning of an existing field, status code, or error code;
- tighten validation so a request that was valid becomes invalid.

Fixing a bug so the server does what the spec already says is not a breaking
change. Fixing a tenant-boundary security failure is also a bug fix, even when
the vulnerable behavior was observable or documented: herald may tighten
authorization so a credential or session no longer crosses into another
project. Those corrections are exceptional, are never a substitute for the
deprecation path on ordinary semantic changes, and are called out as breaking
security hardening in the release notes. Every other semantic change that
users could depend on *not* happening goes through deprecation (below) and
lands only in the next major version.

### Enum values: additive, with caution

Adding an enum value is additive for senders but not invisible to receivers.
A server-emitted value — an email status, an event `type` (the contract's
`EventType`), a mode — can appear in a response a strict client never
handled. Clients should treat an unknown enum value as "something new" and
degrade gracefully (log it, render it raw), not fail. Herald calls new enum
values out in the release notes when they first ship.

## Deprecation

A deprecated surface keeps working exactly as before. Deprecation is an
announcement, not a behavior change, with three parts, all in the **first
release** that marks it:

1. an entry in that release's GitHub release notes (see Versioning);
2. `deprecated: true` on the operation (or schema property / parameter) in
   `api/openapi.yaml`, so `/openapi.json` carries it machine-readably;
3. a named replacement or migration path in the release notes.

**Minimum window: 6 months.** Removal happens only in the next major version
(v2) *or* after 6 months — whichever is **later**. A surface deprecated in
1.2 therefore survives at least until max(1.2 + 6 months, the v2 release).

There is no `Sunset` or `Deprecation` response header today, and the
middleware has no header idiom for one (it sets `X-Request-Id`,
`Retry-After` on 429, and `WWW-Authenticate` — that is all). Do not build on
a header that is not emitted; the three announcement channels above are the
contract. If a header is ever added it will itself be additive.

## Versioning

- **Releases are SemVer tags.** A `v*` tag push (e.g. `v0.2.0`, `v0.3.0`)
  runs the GoReleaser workflow: static binaries, container image tags
  (`<major>.<minor>` and full versions), and release notes generated from
  the commit history (`use: github`, excluding `docs:`/`chore:`/`ci:`).
  There is no hand-kept `CHANGELOG.md`; the GitHub Release for a tag is the
  changelog. From v1.0, upgrade-relevant items — deprecations, new enum
  values, migrations an operator must run — are called out in the release
  notes body, not only in the generated commit list.
- **This guarantee attaches to the 1.x line.** The 0.x tags (`v0.1.0`,
  `v0.2.0`, `v0.3.0`) predate it; per SemVer, 0.x minors may break. Nothing
  in v1 depends on 0.x behavior staying put.
- **`x-herald-since` is the per-operation record.** Every operation in
  `api/openapi.yaml` carries it today (every operation: `/v1`, `/resend/*`,
  `/feedback/ses` - count from the spec, do not hardcode it here), with
  values like `v0.1` … `v1.0`, plus the historical
  `proposed` label on operations documented before they were implemented
  (the session and `/resend/*` operations). A test
  (`TestEveryOperationHasXHeraldSince`) fails if a new operation ships
  without one, so the record stays complete. It is operation-level only —
  there is no per-field `since` today, so "which release added this field"
  is answered by the release notes and the spec diff, not by the marker.
- **Migrations are forward-safe.** Goose migrations are embedded and
  timestamp-named. The repo rule (AGENTS.md): *merged migrations are
  append-only* — never edit or renumber one that has merged; ship the fix
  as a new timestamped migration. A branch re-stamps its own unmerged
  migration if `main` gained a newer one; that is not an edit. Downgrading
  across released versions is not a supported path: the `migrate down`
  sections exist for development (the pre-push check runs up → down to zero
  → up), not as an operator rollback for data a release has written.

## Errors

The error envelope is `{ "error": { "code", "message", "request_id" } }`
(the `fail` helper in middleware; `message` says what happened and what to
do, `request_id` matches the `X-Request-Id` response header).

- **`code` is the stable contract.** A code keeps its meaning and its HTTP
  status within v1; codes are not reused for a different failure. AGENTS.md
  requires every failure to go through `fail` with a stable code.
- **`message` may change.** Wording, casing, and hints are free to improve.
  Branch on `code`, never on `message` text.

`/resend/*` uses Resend's envelope (`{ "statusCode", "name", "message" }`)
where `name` carries the same stable code — same rule, different envelope.

## Webhooks follow the same rule

Outbound webhook payloads are covered like other `/v1` responses: additive
fields only within v1, no renames, no type changes. The payload is
`{ "type", "occurred_at", "data": { "event_id", "subject_type",
"subject_id", actor fields…, "fields" } }`, signed with the Standard
Webhooks scheme (`webhook-id`, `webhook-timestamp`, `webhook-signature`
headers). The signature scheme does not change in v1.

Event `type`s come from the contract's `EventType` enum, so the enum caution
applies twice over: a new type is additive, but an endpoint subscribed to a
prefix filter (e.g. `email.*`) will receive it without any config change.
`data.fields` is the event's stored object and gains keys additively.

## What this does not cover

- **The dashboard app itself.** The SPA served at `/` (`web/dist`, embedded
  at build time) is not an operation in the spec, and its screens, routes,
  and assets carry no stability promise. There are no dashboard-private
  endpoints to exclude, though: everything the dashboard calls is a `/v1`
  operation in `api/openapi.yaml` (ROADMAP §6: "no private endpoints"), so
  session-authenticated operations — `/v1/auth/*`, `/v1/me/*` — are covered
  by the same additive rule as key-authenticated ones.
- **`/resend/*`.** This is a compatibility surface, not herald's native API:
  its shapes track Resend's public API so an existing integration works by
  changing only the base URL and key (see the spec's own description). When
  Resend's shapes move, `/resend/*` follows them; herald announces such
  moves in upgrade notes rather than freezing them here.
- **Provider callbacks.** `/feedback/ses` and the
  `/v1/providers/{provider}/webhook/{id}` operations accept provider-defined
  payloads (SES/SNS, Mailgun, Postmark, …). Their request formats are the
  providers' contracts, not herald's; what herald promises is the behavior
  the spec describes (accept, record, respond), and changes there are
  announced in upgrade notes.
- **Operational surfaces.** `/healthz`, `/readyz`, `/metrics`, and
  `/openapi.json` are not `/v1` operations. They exist for probes, scraping,
  and contract discovery; the `/v1` freeze says nothing about them.
- **The MCP server.** `herald-mcp` is a stdio tool surface over the public
  REST API (see [mcp.md](mcp.md)); it adds no HTTP API. Its tool list is
  versioned with the binary, not by this policy — the REST calls it makes
  are covered as `/v1` operations.

## How it is enforced today

Honestly: by procedure plus two tests, not by a spec-diff bot (there is
none today).

- **Spec first.** AGENTS.md: add or change the operation in
  `api/openapi.yaml` before backend or dashboard work; keep its
  `x-herald-since`. No fake endpoints — a route works end-to-end or does
  not exist.
- **`TestRoutesAreInTheSpec`** fails for any registered `/v1`, `/resend/*`,
  or `/feedback/*` route the spec lacks, so the server cannot grow surface
  the contract does not describe.
- **`TestEveryOperationHasXHeraldSince`** fails if any operation in the spec
  lacks a well-formed `x-herald-since`, so the machine-readable record this
  policy points at stays complete.
- **Migrations append-only** once merged (AGENTS.md), verified by the
  pre-push migration cycle (up, down to zero, up again).
