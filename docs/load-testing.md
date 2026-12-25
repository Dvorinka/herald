# Load testing (ROADMAP §7.4)

> **Status:** executable harness (`scripts/loadtest`), measured locally
> 2026-12-13. Three §7.4 targets pass on this machine, two miss. The
> misses are findings, recorded below with their likely bottlenecks;
> the ROADMAP §7.4 item therefore stays unticked. This document is the
> evidence, not a certification (see [Limitations](#limitations)).
> A same-day follow-up fixed the two list misses at 1M; see
> [Follow-up measurement](#follow-up-measurement-list-perf-fix-2026-12-13-same-machine).
> A later same-day re-run under a 2 vCPU / 4 GB approximation (below)
> is the §7.4 verdict evidence: send-accept and outbound miss there,
> so the ROADMAP §7.4 item stays unticked. A still-later re-run after
> the #299/#301/#302/#308 perf slices (below) measured the same two
> misses under heavier host load, with inbound/webhook also missing
> that evening; the item stays unticked. A 2026-12-14 re-run under the
> executable #311 method in a calmer window (below) restored
> inbound/webhook to PASS and brought send/outbound close (medians
> still miss), so the item stays unticked. On 2026-12-24, after the
> S10 trims and the send-accept round-trip reduction (below), send-accept
> passes 3/3 calm reps (p99 23.7-26.1 ms vs 50 ms). A constrained 3-rep
> full-suite run on Proxmox CT 903 passed every §7.4 target including all
> 1M list subpaths, and a separate 10M-row list run on the same CT measured
> first-page/deep/status p95 3.9-4.1 ms (PASS) but `q` search p95
> 9234.8 ms (MISS). The 10M target is therefore measured; the `q` search
> miss keeps the item unticked (see [Proxmox constrained 3-rep full suite
> and 10M list (2026-12-24)](#proxmox-constrained-3-rep-full-suite-and-10m-list-2026-12-24)).
> On 2026-12-25 the sampled trigram-prefix prefilter closed that miss: the
> 10M-row list run passed all four subpaths (`q` search p95 140.6 ms) and
> the constrained 3-rep full suite passed every §7.4 target (see
> [Proxmox constrained 10M list closure and 3-rep suite
> (2026-12-25)](#proxmox-constrained-10m-list-closure-and-3-rep-suite-2026-12-25)).

## Run it

Needs a Postgres whose role may `CREATE DATABASE` (the dev Compose
database qualifies). The harness creates its own scratch database
(`herald_load_<random>`), migrates it, and drops it afterwards
(`-keep-db` keeps it). `HERALD_DATABASE_URL` is read from the
environment and never printed. This mirrors
[docs/broadcast-load-proof.md](broadcast-load-proof.md) exactly; the
harness is deliberately **not** part of `just check` / CI.

```bash
just db                                            # Postgres in Docker, once
just load-test                                     # the measured run below (minutes)
# equivalent, longhand:
set -a; . ./.env; set +a
go run ./scripts/loadtest -send-requests 3000 -send-concurrency 16 \
  -inbound-requests 200 -inbound-concurrency 8 \
  -webhook-events 200 -list-seed 1000000 -list-reps 20 -outbox-workers 4
```

Smaller smokes (seconds):

```bash
go run ./scripts/loadtest -only send,inbound,webhook -send-requests 200 -inbound-requests 50 -webhook-events 50 -list-seed 1000
go run ./scripts/loadtest -only outbound -send-requests 3000 -outbox-workers 8 -list-seed 1000
```

Flags: `-send-requests`/`-send-concurrency` (1500/16),
`-inbound-requests`/`-inbound-concurrency`/`-inbound-size` (200/8/1 MiB),
`-outbox-workers` (4), `-webhook-events`/`-webhook-workers`/
`-webhook-concurrency` (200/1/16), `-list-seed` (200000),
`-list-reps` (20), `-timeout` (30m), `-only` (phase subset),
`-strict` (exit non-zero when a target misses; default reports only),
`-keep-db`.

## What it measures

One in-process HTTP server (`api.New` over `httptest` — real loopback
HTTP) and the production background workers, against a scratch
database seeded with one project and one verified sending domain with
a real DKIM key (so sends pay production signing cost). Phases:

1. **send-accept** — `POST /v1/emails` at the configured concurrency
   with the outbox workers stopped, so provider time is excluded by
   construction. A 25-post unmeasured warmup runs first (pools and
   planner caches are not the steady-state accept path). Client-observed
   latency per request.
2. **inbound** — `POST /v1/inbound` (`message/rfc822`) with 1 MiB
   messages (unique Message-ID and body per request; no dedup
   shortcut), timed to the 202. Raw MIME is persisted before the 202
   by the production accept path.
3. **outbound** — production outbox workers drain the queued rows to
   an in-process counting SMTP sink on `127.0.0.1` (broadcast-load's
   sink pattern, with per-message accept timestamps). Sustained rate
   is sink acceptances per second, first-to-last and over a steady
   window (first 10% discarded).
4. **webhook** — one endpoint subscribed to `email.sent` (loopback
   sink, private-allowlist guard); events are recorded through
   `store.RecordEvent` (the production fan-out transaction) while the
   production dispatcher (`-webhook-workers` goroutines; production
   runs one) delivers them. Lag per delivery is first-attempt time
   (`attempts[0].at` minus its duration) minus the delivery's
   `created_at`.
5. **dashboard-list** — `-list-seed` emails plus one recipient each,
   bulk-inserted with `generate_series` (statuses spread over the
   last year), `ANALYZE`, then the real `GET /v1/emails` handler
   (list + `status_counts`) timed on the first page, a deep cursor
   page, a status filter, and a `q` search — 3 warmups, then
   `-list-reps` samples. `EXPLAIN ANALYZE` for the underlying
   list/count queries is printed as query-plan evidence.

Every phase prints one stable `RESULT phase=… p50=… p95=… p99=…
verdict=PASS|MISS` line and a final `SUMMARY`.

## Measured results (2026-12-13, this machine)

Machine: host `tdub`, Linux amd64, **16 cores** (`nproc=16`,
`GOMAXPROCS=16`), **13.5 GiB RAM total**, Go 1.27.5, Docker Postgres
16.15 on loopback, loopback SMTP/HTTP sinks, DKIM signing on every
send. No CPU/memory limits were applied to the harness or Postgres.
This host is substantially bigger than the §7.4 reference machine
(2 vCPU / 4 GB) and is shared with other containers, so treat the
passes as necessary-but-not-sufficient evidence for 2 vCPU / 4 GB,
and the misses as real findings (more hardware was available here,
not less). Commands: the longhand run above for the main table;
`-only outbound` probes for the worker-count rows.

| §7.4 path | Target | Measured (this machine) | Verdict |
|---|---|---|---|
| `POST /v1/emails` accept | p99 < 50 ms | n=3000, concurrency 16: p50 8.0 ms, **p99 28.1 ms**, max 49.7 ms, 0 errors (1773/s accepted with workers stopped) | **PASS** |
| Sustained outbound | 100 msg/s | 1 worker: 46/s · 4 workers: 77/s steady (`-only outbound`, 3000 queued) · 8 workers: 227/s steady on this 16-core host. Full-sequence run with 4 workers after the inbound phase: 52/s. Follow-up after bounded-concurrency delivery landed (same host, interleaved before/after reps, 1525 queued): one sequential worker loop steady 50–65/s across 8 reps (mean ~57/s); one worker now delivering 8 at a time: 65–114/s across 4 reps (median ~76/s), 2 workers × 8: 140/s, 4 × 8: 191/s. Batch-claim follow-up (same host, interleaved before/after reps, 3000 queued): 1 worker before steady 36.7 / 42.4 / 75.7/s (median 42.4/s) vs after 75.4 / 103.6 / 104.4/s (median 103.6/s); 2 workers single reps 119.3/s → 180.5/s | **MISS** (reference host unproven; clears 100/s at one worker in only 2 of 3 reps here — see the follow-ups under [Bottlenecks](#bottlenecks-behind-the-misses)) |
| `POST /v1/inbound` 1 MB | p99 < 200 ms to 202 | n=200, 1 MiB each, concurrency 8: p50 32.4 ms, **p99 49.2 ms**, 0 errors | **PASS** |
| Webhook fan-out lag | p95 < 5 s event → first attempt | n=200 burst, 1 dispatcher: p50 3.35 s, **p95 4.45 s**, max 4.61 s | **PASS, thin margin** |
| Dashboard list views | < 300 ms on 10M emails | At **1M** seed: first page p95 128 ms, deep cursor 132 ms, status filter 137 ms — but `q` search p95 8.7 s. **Follow-up fix measured:** first page p95 12.0 ms, deep cursor 11.6 ms, status filter 11.7 ms, `q` search p95 169.6 ms (see follow-up below) | **MISS originally; PASS at 1M after the follow-up fix** (10M: counts are O(cap) now; `q` caveat below) |

Raw lines from the main run:

```
RESULT phase=send-accept target="p99<50ms" n=3000 errors=0 p50=8.0ms p95=14.6ms p99=28.1ms max=49.7ms verdict=PASS
RESULT phase=inbound target="1MB p99<200ms to 202" n=200 errors=0 p50=32.4ms p95=40.4ms p99=49.2ms max=50.0ms verdict=PASS
RESULT phase=outbound target=">=100/s" queued=3025 sink=3025 workers=4 sustained=55.5/s steady=52.3/s drain=54.723s verdict=MISS
RESULT phase=webhook target="event->first-attempt p95<5s" n=200 errors=0 p50=3347.9ms p95=4454.3ms p99=4585.9ms max=4610.1ms verdict=PASS
RESULT phase=list-first-page target="p95<300ms at seed=1000000" n=20 errors=0 p50=127.1ms p95=128.4ms … verdict=PASS
RESULT phase=list-deep-cursor target="p95<300ms at seed=1000000" n=20 errors=0 p50=130.3ms p95=132.0ms … verdict=PASS
RESULT phase=list-status-sent target="p95<300ms at seed=1000000" n=20 errors=0 p50=133.5ms p95=137.3ms … verdict=PASS
RESULT phase=list-search-q target="p95<300ms at seed=1000000" n=20 errors=0 p50=6465.0ms p95=8662.1ms … verdict=MISS
PLAN name=first-page seq_scan_on_emails=false … Index Scan Backward using emails_pkey … Execution Time: 0.052 ms
PLAN name=deep-cursor seq_scan_on_emails=false … Index Scan Backward using emails_pkey … Execution Time: 0.062 ms
PLAN name=status-counts seq_scan_on_emails=true … Parallel Seq Scan on emails … Execution Time: 145.919 ms
PLAN name=search-q seq_scan_on_emails=false … Parallel Index Scan Backward using emails_pkey … Execution Time: 438.275 ms
DETAIL phase=list seeded=1000000 in 2m5.816s
DETAIL phase=list emails_total_size=654 MB emails_indexes_size=375 MB
```

### Follow-up measurement: list-perf fix (2026-12-13, same machine)

The two dashboard-list misses were fixed in a follow-up change
(covering facet indexes + pg_trgm indexes + a capped per-status facet
query and a probe-decided trigram candidate UNION for `q`; see the
migration `list_perf_indexes`). Re-running `-only list` at the same
**1M** seed / 20 reps on this machine, fresh scratch database:

```
RESULT phase=list-first-page target="p95<300ms at seed=1000000" n=20 errors=0 p50=11.2ms p95=12.0ms … verdict=PASS
RESULT phase=list-deep-cursor target="p95<300ms at seed=1000000" n=20 errors=0 p50=10.7ms p95=11.6ms … verdict=PASS
RESULT phase=list-status-sent target="p95<300ms at seed=1000000" n=20 errors=0 p50=10.4ms p95=11.7ms … verdict=PASS
RESULT phase=list-search-q target="p95<300ms at seed=1000000" n=20 errors=0 p50=168.3ms p95=169.6ms … verdict=PASS
DETAIL phase=list seeded=1000000 in 5m57.53s
DETAIL phase=list emails_total_size=792 MB emails_indexes_size=514 MB
```

Before/after on the underlying queries (EXPLAIN ANALYZE on a seeded
1M scratch DB, steady-state after `VACUUM ANALYZE`): status-count facet
parallel seq scan 141 ms → capped per-status index-only probes
~1.5 ms per present status (12 branches, O(statuses × 10,001) index
tuples at any table size); `q` list query 3,186 ms → 24 ms trigram
bitmap UNION; `q` facet count 2,910 ms → 26 ms. The same shapes were
applied to inbound lists (200k-row scratch: facet seq scan 29 ms →
~1.5 ms per capped branch; `q` list 223 ms → 13 ms). Costs of the fix,
recorded honestly: indexes grow from 373 MB to 514 MB at 1M rows
(+141 MB, ~+1.4 GB projected at 10M), and bulk seeding slowed from
2m06s to 5m58s because inserts maintain the trigram indexes. Search
semantics are unchanged (existing list/search tests pass unmodified);
a `<3`-character `q`, a `q` with JSON-escaped characters (`"`, `\`,
controls), or a `q` whose branch alone matches ≥10,001 rows falls back
to the previous per-row predicate, which is the fast shape for dense
matches and the only exact shape for the escaped cases.

### Follow-up measurement: send-accept under a 2 vCPU constraint (2026-12-13, same machine)

The unconstrained send-accept PASS above (p99 28.1 ms on 16 cores)
does not answer the §7.4 question on the reference host. This
follow-up re-runs only the send phase under the same constraint
method used for the constrained verdicts: a dedicated Postgres 16
container (`--cpus=2 --cpuset-cpus=0,1 --memory=3g`) and the harness
binary built before/after the fixes below, each run via
`systemd-run --user --scope -p MemoryMax=1G --setenv=GOMAXPROCS=2
taskset -c 0,1` — so herald and Postgres share two logical CPUs that
are SMT siblings of one physical core (stricter than a
2-physical-core reading, as before). Params match the #298
constrained runs where the phase allows: `-only send
-send-requests 3000 -send-concurrency 16` (the harness send phase
sends no `Idempotency-Key`, template or attachments, one recipient
per mail; those paths are profiled by probe below, not by this
harness). Host weather during the reps was worse than #298's
counted runs: 1-minute load 3.3–5.7 at rep starts.

**Profile (sequential probe on the same constrained setup, warm,
n=200 unless noted).** Standalone accept-path queries cost ~0.13–0.16 ms
each end-to-end (server execution 0.02–0.06 ms by `EXPLAIN ANALYZE`;
the rest is pgx round trip + parse on the pinned core):
`Authenticate` ~0.16 ms, the separate `EffectiveRateLimit` projects
lookup ~0.13 ms (paid per key request even with buckets disabled),
`DomainByName` ~0.15 ms, `SuppressedAddresses` ~0.13 ms against an
empty table (but shaped as a full scan of the project's
suppressions, transferring every row per send). A statement inside a
transaction costs ~0.11 ms (6×`SELECT 1` + commit: 0.71 ms; empty
commit: 0.25 ms), while `CreateEmail` — the accept transaction
itself (email insert, recipient inserts, event insert + webhook
fan-out probe, `last_event_at` update, commit) — measured p50
4.3–13.4 ms across probe runs, i.e. dominated by the write commit
(WAL flush on the shared NVMe) and the email row's index
maintenance, not by statement count. `FindIdempotentEmail` on a key
miss cost ~0.43 ms (BEGIN + expired-sweep DELETE + SELECT + COMMIT);
template rendering and attachment handling are not exercised by the
harness send phase (rendering is CPU-only on already-fetched
template rows; URL-attachment fetch constructed an HTTP client and
transport even when no attachment had a URL).

**Fixes landed with this measurement** (semantics unchanged; the
existing send/idempotency/suppression test suites pin them):
rate-limit overrides now ride along on `Authenticate`'s existing
projects join (−1 query per key request; the standalone
`EffectiveRateLimit` lookup is gone); `FindIdempotentEmail` is a
read-only SELECT with the expiry predicate instead of a committing
transaction with a sweep (−1 tx/commit per keyed send; the create
transaction still sweeps expired keys before inserting, probe
0.43 ms → 0.15 ms); `SuppressedAddresses` fetches only rows that can
match the recipients (exact-address or recipient-domain entries via
the existing partial `lower()` indexes) instead of every suppression
in the project, with the exact-beats-domain precedence unchanged;
the accept transaction stamps `last_event_at` in the email INSERT
(`now()` is transaction-constant in Postgres, so the value is
identical to the removed follow-up UPDATE's) and inserts recipients
one statement per kind instead of one per recipient; URL-attachment
fetch returns early when no attachment carries a URL. Net for the
harness shape: 9 statements + 1 commit → 7 statements + 1 commit
per accepted send (plus, for keyed sends, one fewer transaction).

**Before/after, interleaved reps** (B = before, A = after; all
n=3000, 0 errors, all MISS):

```
B1 p50=25.4ms p95=37.6ms  p99=114.0ms max=325.1ms
A1 p50=24.1ms p95=61.3ms  p99=247.7ms max=347.7ms
B2 p50=32.5ms p95=69.1ms  p99=178.5ms max=334.6ms
A2 p50=25.0ms p95=55.2ms  p99=69.4ms  max=229.0ms
B3 p50=27.0ms p95=43.4ms  p99=72.2ms  max=278.6ms
A3 p50=23.0ms p95=48.6ms  p99=71.6ms  max=239.9ms
A4 p50=27.3ms p95=55.9ms  p99=173.2ms max=1147.7ms  (after recipient batching; 1-recipient shape unchanged)
```

Medians: p50 27.0 ms → 24.6 ms (−9%, every A rep's p50 at or below
the B median); p95/p99 medians do not improve within the noise
(B p99 median 114.0 ms over 3 reps; A p99 median ~122 ms over 4,
with spikes on both sides — A1 247.7 ms and A4's 1147.7 ms max are
shared-host weather at load ~6, not a regression signal: B2 the
same hour spiked to 178.5 ms). **Verdict under constraint: still
MISS in every rep**, by ~2×+ at the median. The remaining wall is
the per-send write commit and index maintenance inside the accept
transaction on one shared physical core — cutting either means
weakening durability (e.g. `synchronous_commit=off`) or dropping
indexes the list paths need, both semantic changes this pass does
not make. Send-accept under constraint joins outbound as an open
§7.4 gap; the ROADMAP item stays unticked.

## Bottlenecks behind the misses

No optimizations were attempted for this pass beyond measurement;
these are the profiles to take into a follow-up, in the order the
bounds break:

- **Outbound throughput is commit-bound, not provider-bound (here).**
  Each send is a chain of fsync'd transactions — claim, suppression
  recheck, DKIM signing, a fresh SMTP connection to the sink,
  mark-sent, event fan-out — so one claim loop sustains ~46/s on this
  host and parallelism comes only from more claim loops (workers or
  replicas; `ClaimEmail` is `SKIP LOCKED`, so both are safe by
  design). The broadcast proof measured the same wall (~30/s single
  loop, 77/s average over a 50k drain at 4 workers). Eight loops
  cleared 100/s here (227/s steady), but that is eight loops on 16
  cores; on the 2 vCPU reference host the loop count that clears
  100/s is unproven, and a real provider adds TLS setup and its own
  rate limit on top. A production-shaped fix would attack per-send
  transaction count or connection reuse, not loop count.

  *Follow-up — bounded-concurrent delivery.* The outbox worker now
  claims sequentially (ordering and the direct per-destination cap
  are still evaluated claim-by-claim) and delivers up to 8 claimed
  emails concurrently (`defaultDeliveryConcurrency` in
  `internal/outbox`; pool 1 restores the sequential path exactly).
  Per-email transaction boundaries, suppression-before-handoff,
  per-email failover order and the lease-reclaim semantics on cancel
  are unchanged. A component probe on this host (60 messages each)
  put the chain at: claim-only ~5 ms/op, full chain with an instant
  provider ~13.3 ms/op, full chain to the loopback SMTP sink
  ~13.4 ms/op (provider latency ≈ 0 here), DKIM signing alone
  ~1.0 ms/op — the rest is Postgres transactions and queries.
  Interleaved before/after reps at one worker (1525 queued) moved
  steady throughput from 50–65/s (mean ~57/s over 8 reps) to
  65–114/s (median ~76/s over 4 reps); 2 workers × 8 measured
  140/s and 4 × 8 measured 191/s in single reps the same session.
  The host is shared and single reps swing ±2×, so read the ranges,
  not the best rep. What remains after this fix: the single claim
  loop's sequential claim rate (~200/s uncontended) and aggregate
  Postgres commit throughput cap one worker below a reliable
  100/s here; cutting either means faster claims or fewer
  transactions per send, not more delivery goroutines.

  *Follow-up — batch claim.* The worker now claims up to its delivery
  pool size (8) in one store transaction (`ClaimEmails`) instead of
  one committed claim per email, through the same concurrent delivery
  pool. Selection is one recursive statement: each pick reapplies the
  single-claim rules (`FOR UPDATE SKIP LOCKED`, broadcast priority,
  direct fairness, FIFO) with the direct in-flight count augmented by
  the batch's own earlier picks, so the per-destination cap still
  counts committed in-flight sends plus earlier picks in the batch;
  the sending update, per-row attempted/scheduled events (webhook
  fan-out included) and `last_event_at` updates commit once per batch,
  and the claimed rows are read back with one query each instead of
  four per email. Claim-only probe on this host (600 queued, interleaved
  reps in one process): sequential single claims ~5–6 ms/op
  (~160–195/s) vs batch-of-8 ~16–17 ms/batch (~2.0 ms/email,
  ~475–500/s) — about 3×, not 8×. The batch breakdown (instrumented
  probe, means): recursive selection ~8.8 ms (each of the 8 picks
  re-scans/sorts the due set, the same scan a single claim pays),
  in-transaction updates + event inserts ~4.0 ms, the one commit
  ~2.1 ms, batched reads ~1.5 ms. Interleaved `-only outbound` reps at
  3000 queued / 1 worker moved steady throughput from 36.7 / 42.4 /
  75.7/s (median 42.4/s) to 75.4 / 103.6 / 104.4/s (median 103.6/s);
  single 2-worker reps measured 119.3/s before and 180.5/s after. The
  host is shared (other load was running during these reps and the
  before-reps themselves swung 2×), so read the medians and the pairs,
  not any single rep. What remains the wall now: the recursive
  selection's repeated due-set scans inside the claim, and the
  delivery chain's own per-send commits (suppression-checked event,
  mark-sent) — cutting either means a cheaper selection shape or fewer
  transactions per send, not more claim batching.

  *Follow-up — batched outcome commits.* The delivery pool no longer
  writes each send's outcome as it goes. `send` now accumulates the
  whole outcome in memory (terminal transition, suppression_checked
  and failover events, recipient suppressions, provider-health
  mirrors, bounce suppressions) and the pool commits every outcome of
  the batch in one transaction (`store.CommitSendOutcomes`) after the
  batch drains: 2 commits per send → 1 per batch on the instance-
  provider path, 3 → 1 with a provider row. Reads stay immediate
  (suppression recheck before every handoff, in-memory health tracker
  updated at handoff time), so failover/cooldown decisions inside a
  claim are unchanged; the terminal update carries a
  `status='sending'` guard so a lost-commit retry or a lease race
  skips instead of duplicating events. Durability: rows stay
  'sending' until the batch commit lands, so a crash or failed commit
  replays the batch through the lease (at-least-once, as before) and
  never loses a committed outcome. Best-effort mirrors keep their old
  tolerance via savepoints (a failing bounce suppression or health
  mirror no longer blocks the outcome it rode with). One visible
  change: `email.suppression_checked` lands with the batch commit
  instead of before the handoff, so a cancelled batch leaves no
  suppression_checked events behind.

  Profile before the change (this host, warm, component probe):
  reads 0.12–0.20 ms each; `RecordEvent` transaction 2.7 ms;
  mark-sent transition transaction 3.4 ms; provider-health exec
  2.0–2.3 ms; batch claim 17.4 ms/8 (~2.2 ms/email). The same probe's
  full sequential drain (instant provider, concurrency 1) went
  78.2/s → 98.1/s. Harness reps this session do **not** separate the
  configs: interleaved 1-worker reps on the shared host were bimodal
  for both binaries (unconstrained 1500-queued steady: before
  146.7/63.2/s, after 95.1/143.3/s; constrained #298-method reps hit
  the stalled mode for both, with single unstalled reps at 125.3/s
  before and 143.1/s after; host load swung 2→27 during the reps).
  Read the commit-count reduction and the probe as the evidence, not
  a harness-proven rate: **§7.4 outbound stays MISS/unticked** — no
  reliable constrained pass either way, and the remaining serial
  claim (~2 ms/email) plus the stalled-mode Postgres behaviour are
  the next walls.
- **Every dashboard list call pays a full status count.** `GET
  /v1/emails` runs `CountEmailsByStatus` beside the page fetch. At
  1M rows its plan is a parallel seq scan + hash aggregate at
  ~146 ms (the page queries themselves are 0.05 ms PK index walks —
  first page and deep cursor are genuinely O(page), which is why
  those subpaths read ~130 ms end-to-end: almost all of it is the
  count). The count is linear in table size, so at 10M it projects
  to ~1.5 s and every list view misses 300 ms on the count alone.
  The capped `LEAST(COUNT(*), 10001)` does not short-circuit the
  scan. Candidate follow-ups (not done here): an index that makes
  the count index-only, or counting from a cheaper source.
  *(Follow-up: done exactly that way — covering `(project_id, mode,
  status)` index plus one capped `LIMIT 10001` probe per status, so
  the facet is O(statuses × cap) instead of O(table); ~12 ms HTTP
  pages at 1M and size-independent at 10M. See the follow-up
  measurement above.)*
- **`q` search is a per-row filter over the whole project.** The
  search predicate ORs sender/subject/provider-message ILIKE with
  `EXISTS` probes into recipients and tag values per candidate row;
  at 1M rows that is seconds (p50 6.5 s) even though the simplified
  sender/subject-only plan is a 438 ms parallel index scan. This
  needs a different access path (e.g. trigram indexes on the scanned
  columns, or searching an index-backed subset first); it will not
  speed up with table size.
  *(Follow-up: trigram indexes on every searched column plus a
  deduped candidate UNION, chosen by a capped per-branch probe —
  dense matches keep the legacy ordered walk. 170 ms HTTP at 1M.
  At 10M the trigram posting lists for common trigrams grow with the
  table, so a selective `q` may exceed 300 ms there even though the
  1M seed passes; see the 10M caveat.)*
- **Webhook lag tail is dispatcher queueing.** One dispatcher
  goroutine delivers sequentially (~22 ms per loopback delivery
  including claim/finish transactions), so a 200-event burst puts
  the tail at ~4.5 s — inside the bound here, with no headroom for a
  slow endpoint (each delivery's HTTP attempt blocks the queue) or a
  larger burst. Parallel dispatchers would need `SKIP LOCKED` claim
  concurrency (which the claim already has) wired into `serve`.
  *(Follow-up: done — one Dispatcher now runs up to 8 claim loops in
  `Run` (`WithConcurrency`, default 8; 1 restores the sequential loop
  exactly), the claim's `SKIP LOCKED` keeping concurrent loops off the
  same row and the overdue-endpoint sweep serialised behind a mutex.
  Covered by `TestDispatcherRunDeliversConcurrently`: 8 deliveries to a
  150 ms sink run concurrently instead of serialising. The harness
  pins each spawned dispatcher to concurrency 1, so `-webhook-workers`
  still counts goroutines exactly. §7.4 stays unticked: no constrained
  re-run yet, and send-accept/outbound still miss there.)*

## The 10M caveat, honestly

> **Measured 2026-12-24:** the 10M seed was subsequently run on Proxmox
> CT 903 (see [Proxmox constrained 3-rep full suite and 10M list
> (2026-12-24)](#proxmox-constrained-3-rep-full-suite-and-10m-list-2026-12-24)):
> the no-`q` views pass at ~4 ms p95, and `q` search p95 is 9234.8 ms
> (MISS). The section below is the earlier 2026-12-13 analysis that
> preceded that measurement.
>
> **Closed 2026-12-25:** the sampled trigram-prefix prefilter replaced
> that `q` path (see [Proxmox constrained 10M list closure and 3-rep suite
> (2026-12-25)](#proxmox-constrained-10m-list-closure-and-3-rep-suite-2026-12-25)):
> `q` search passes at 10M (p95 140.6 ms), so the caveat dated below no
> longer applies to the shipped code.

The dashboard target says 10M emails; the measured seed is 1M
(654 MB table + 375 MB indexes, ~2 minutes to seed). Seeding a
faithful 10M locally (and keeping the scratch database disposable)
was judged impractical for this pass, so the 1M run is paired with
query-plan evidence instead of a faked 10M:

- First-page and deep-cursor queries are PK index walks
  (`Index Scan Backward using emails_pkey`, 0.05–0.06 ms at 1M);
  their cost grows like log(n), so those two at 10M are credible
  passes *for the page query itself*.
- The status count is a parallel seq scan (146 ms at 1M) — linear,
  projecting to ~1.5 s at 10M. `GET /v1/emails` cannot answer in
  300 ms at 10M until that changes, regardless of the page query.
- `q` search already misses by 20× at 1M; no extrapolation is
  needed to call it.

So the 10M dashboard target is **not** met: not at 10M (projected,
via the linear count), and not even at 1M for search. The unticked
ROADMAP item points here.

**Follow-up (2026-12-13):** with the capped per-status facet and
trigram candidate UNION, every list subpath passes at 1M (above).
At 10M the no-`q` views are credibly inside 300 ms — the page query
is a PK walk and the facet stops at 10,001 index tuples per status —
while selective `q` search is **not guaranteed** at 10M: its bitmap
scans intersect trigram posting lists that grow with the table
(a recipient-address `q` already cost ~100 ms of posting
intersection at 1M), so common-trigram searches may pass 300 ms at
10M. The ROADMAP item stays unticked on that caveat (and outbound).

## Constrained re-run: 2 vCPU / 4 GB approximation (2026-12-13)

The original runs above were unconstrained on a 16-core host. This
re-run approximates the §7.4 reference host (2 vCPU / 4 GB, Postgres
on the same host) as closely as this machine allows. The harness
binary was built unmeasured from `25f12dba` (#296 batch claim); the
measured runs used a dedicated Postgres container and the harness
pinned to the same two logical CPUs, so herald and Postgres *share*
the 2-CPU budget as on the reference host:

```bash
docker run -d --name herald-load-pg-constrained --cpus=2 --cpuset-cpus=0,1 \
  --memory=3g --memory-swap=3g -p 127.0.0.1:55432:5432 \
  -v herald-load-pgdata-constrained:/var/lib/postgresql/data postgres:16-alpine
go build -o /tmp/loadtest ./scripts/loadtest        # unmeasured build step
# per measured run (HERALD_DATABASE_URL points at the container above):
systemd-run --user --scope -p MemoryMax=1G --setenv=GOMAXPROCS=2 \
  taskset -c 0,1 /tmp/loadtest -only send,inbound,outbound,webhook \
  -send-requests 3000 -send-concurrency 16 -inbound-requests 200 \
  -inbound-concurrency 8 -webhook-events 200 -list-seed 1000 -outbox-workers 1
systemd-run --user --scope -p MemoryMax=1G --setenv=GOMAXPROCS=2 \
  taskset -c 0,1 /tmp/loadtest -only list -list-seed 1000000 -list-reps 20
```

**Enforced:** Postgres cpuset `0,1` plus a `--cpus=2` quota and a
3 GiB cgroup memory ceiling (swap total also 3 GiB); harness
`taskset -c 0,1`, `GOMAXPROCS=2` (the harness prints `numcpu=2
gomaxprocs=2`, confirming the affinity) and a systemd
`MemoryMax=1G` scope — combined memory ceilings sum to the 4 GB
reference. Actual peaks were far below the ceilings: harness RSS
≤104 MiB (`/usr/bin/time -v`), Postgres container ≤852 MiB sampled
(mostly page cache; ≤231 MiB during the list run).

**Approximate, stated plainly:** on this host logical CPUs 0 and 1
are SMT siblings of *one* physical core (both `core_id 0`, AMD
Ryzen 7 5800H), so the enforced budget is 2 logical CPUs on 1
physical core shared by Postgres and the harness — stricter than a
2-physical-core reading of "2 vCPU", comparable to a
2-hyperthread vCPU placement. Per-core speed is *not* constrained
(5800H boost up to ~4.4 GHz, likely faster than a typical cloud
vCPU), the disk is the same shared NVMe as the unconstrained runs
(same device, contested queue — see the discarded attempt below),
Postgres runs its image defaults (128 MB `shared_buffers`), and
the host is shared: 14 other containers and other agents' test
suites were observable, with 1-minute load average 2–5 at counted
run starts and spikes to ~15 between runs.

Two counted reps of `send,inbound,outbound,webhook` at the
production-shaped 1 outbox worker, plus one seeded list run
(20 timed reps per subpath in-harness). Verdicts follow the
per-phase `RESULT` lines (the harness `SUMMARY` for send-accept
counts completed requests only).

| §7.4 path | Target | Measured under constraint | Verdict |
|---|---|---|---|
| `POST /v1/emails` accept | p99 < 50 ms | p99 **84.6 ms / 83.7 ms** (p50 27.6 / 26.2 ms), 0 errors, reps A/B | **MISS** (~34 ms over) |
| Sustained outbound (1 worker) | 100 msg/s | steady **71.8/s** (rep A, full drain) and **3.1/s** (rep B, sink 2040/3025 at the 10-min drain deadline) | **MISS** (best rep still 28/s short) |
| `POST /v1/inbound` 1 MB | p99 < 200 ms to 202 | p99 **181.1 ms / 196.6 ms** (max 221.2 ms in rep B) | **PASS, thin margin** (≤19 ms) |
| Webhook fan-out lag | p95 < 5 s | p95 **2.31 s / 1.34 s**, n=200 each | **PASS** |
| Dashboard list views | < 300 ms on 10M emails | At **1M** seed: first page p95 12.9 ms, deep cursor 12.7 ms, status filter 13.3 ms, `q` search 172.9 ms (n=20 each) | **PASS at 1M** (10M: same caveat as below) |

Raw lines (rep A is the 71.8/s drain; rep B differs only in the
outbound line, plus webhook p95 1337.0 ms):

```
RESULT phase=send-accept target="p99<50ms" n=3000 errors=0 p50=27.6ms p95=57.6ms p99=84.6ms max=334.2ms verdict=MISS
RESULT phase=inbound target="1MB p99<200ms to 202" n=200 errors=0 p50=90.7ms p95=150.2ms p99=181.1ms max=190.4ms verdict=PASS
RESULT phase=outbound target=">=100/s" queued=3025 sink=3025 workers=1 sustained=69.1/s steady=71.8/s drain=44.104s verdict=MISS
RESULT phase=outbound target=">=100/s" queued=3025 sink=2040 workers=1 sustained=3.4/s steady=3.1/s drain=10m0.001s verdict=MISS
RESULT phase=webhook target="event->first-attempt p95<5s" n=200 errors=0 p50=1325.1ms p95=2312.3ms p99=2407.4ms max=2431.7ms verdict=PASS
DETAIL phase=list seeded=1000000 in 7m1.619s
RESULT phase=list-first-page target="p95<300ms at seed=1000000" n=20 errors=0 p50=11.9ms p95=12.9ms … verdict=PASS
RESULT phase=list-deep-cursor target="p95<300ms at seed=1000000" n=20 errors=0 p50=12.0ms p95=12.7ms … verdict=PASS
RESULT phase=list-status-sent target="p95<300ms at seed=1000000" n=20 errors=0 p50=11.8ms p95=13.3ms … verdict=PASS
RESULT phase=list-search-q target="p95<300ms at seed=1000000" n=20 errors=0 p50=171.2ms p95=172.9ms … verdict=PASS
PLAN name=search-q … Bitmap Index Scan on emails_subject_trgm … Execution Time: 28.385 ms
```

Two honest footnotes. (1) Outbound is bimodal under this
constraint: diagnostic probes against the same container (killed
mid-drain, not counted as reps) showed batch-claim picks at
10–90 ms when unstalled — a first-pick `EXPLAIN ANALYZE` is a
10.7 ms seq scan + top-N sort over 2,697 due rows — but also
group-commit waits of ~0.8 s across backends and an autovacuum
`VACUUM ANALYZE` competing for the one Postgres core; the harness
itself used 25% CPU over rep A's 60 s but only 2% over rep B's
10m15s, i.e. it was blocked on Postgres, not computing. Read the
71.8/s as the unstalled mode and ~3/s as the stalled mode; both
miss 100/s at one worker. (2) A first constrained attempt at
14:14 was discarded wholesale: every phase collapsed together
(send p99 2.6 s, outbound 2.5/s, webhook p95 16.3 s) while host
load climbed 3.7 → 14.6 and a 200-autocommit probe measured
~62 ms/commit (vs ~7 ms when the counted reps ran). It is
evidence of shared-host sensitivity, not of herald on 2 vCPU.

**§7.4 verdict under constraint: not met.** Send-accept p99
misses by ~34 ms in every counted rep (83.7–84.6 ms vs 50 ms),
and outbound at the production 1-worker count misses in both
modes (71.8/s best case, ~3/s stalled, vs 100/s) — the remaining
wall is the same one named above, now with less CPU to hide it:
per-pick due-set scans in the claim plus per-send commit chains
serialising on one Postgres core. Inbound passes with ≤19 ms of
margin, webhook passes with ≥2× margin, and dashboard lists pass
at 1M essentially unchanged from the unconstrained run (index
walks and capped probes barely notice 2 CPUs; the 10M `q` caveat
below is carried over verbatim). Because send-accept and outbound
miss under the constraint, the ROADMAP §7.4 item stays unticked;
the gaps to close are exactly those two numbers (p99 −34 ms,
outbound +28/s in the best mode). The SMT-sibling pinning above
is stricter than a 2-physical-core host, so a future tick needs
either a measured pass on real 2-core hardware or a re-run pinned
to two physical cores — not this run re-read more optimistically.

**Follow-up (2026-12-13): SMTP connection reuse.** The `smtp` provider
opened a fresh connection per message — dial, EHLO, STARTTLS and AUTH
PLAIN on every send. It now pools up to 8 idle connections per provider
instance: a send whose DATA completes with 250 returns its connection
to the pool and the next send starts a fresh MAIL transaction on it;
any failure closes the connection instead of pooling a session in an
unknown state. Covered by `internal/provider` tests (one EHLO/AUTH for
three sends; a rejected DATA discards the connection). The §7.4 item
stays unticked until a constrained re-run measures the outbound number
against 100/s.

**Follow-up (2026-12-13): materialized due-set claim.** The batch claim
(`ClaimEmails`) no longer re-scans the due set per pick: the due rows, their
effective provider type, destination domains and fresh-sending in-flight
counts are materialized once (the due scan takes `FOR UPDATE SKIP LOCKED`),
and the recursive picks walk that set applying the same broadcast /
fairness / per-destination-cap / FIFO rules, augmented by earlier picks in
the batch. This removes the per-pick seq scan + top-N sort over the due set
named above (10.7 ms over 2,697 due rows on the first pick). Semantics are
covered by the existing store claim tests (concurrent claimers disjoint,
direct cap/fairness, broadcast ordering). The §7.4 item stays unticked
until a constrained re-run measures send-accept p99 and outbound against
their targets.

## Constrained re-run after the perf slices (2026-12-13, later the same day)

> **Supersession:** this section is the current §7.4 verdict evidence
> under constraint and supersedes the verdicts of the
> [constrained re-run above](#constrained-re-run-2-vcpu--4-gb-approximation-2026-12-13)
> (earlier the same day). The earlier sections are kept intact as
> history; only their verdicts are superseded, by date.

Since that verdict, three perf slices landed: #299 (send-accept trim:
9 statements + commit → 7 + commit, −9% p50 unconstrained), #301 (SMTP
connection pooling), #302 (batched outcome commits: 2–3 commits per
send → 1 per batch; sequential probe 78→98/s unconstrained), and #308
(materialized due-set batch claim, removing the per-pick due-set scan).
This re-run repeats the #298 method unchanged to see whether the
constrained verdicts move: dedicated Postgres 16.15 container
`--cpus=2 --cpuset-cpus=0,1 --memory=3g --memory-swap=3g` (port 55433
because 55432 was already held by an unrelated container that day; the
port is not part of the method), harness binary built from current
`main` and run per measured invocation as
`systemd-run --user --scope -p MemoryMax=1G --setenv=GOMAXPROCS=2
taskset -c 0,1 /tmp/loadtest …` (the harness prints `numcpu=2
gomaxprocs=2`, confirming the affinity). Phase params match #298:
send 3000 @ concurrency 16, inbound 200 × 1 MiB @ 8, outbound 3000
queued at the production-shaped 1 outbox worker, webhook 200 events
(harness-pinned 1 dispatcher, as #298), lists at 1M seed / 20 reps.
Send and outbound ran as 3 interleaved reps (S₁O₁S₂O₂S₃O₃, no
before/after binaries exist any more — every rep is "now"); inbound +
webhook 2 reps; lists 1 run. No harness changes were needed.

**Machine spec and weather, stated plainly.** Same host/SMT
approximation as #298 (logical CPUs 0,1 = SMT siblings of one physical
core on the Ryzen 7 5800H, Postgres and harness sharing the budget,
same shared NVMe, Postgres image defaults). Host load was worse than
#298's counted runs: 1-minute load at rep starts ranged 3.3–10.3
(5-minute 5–12) versus 2–5 for #298, swap was 8.1/10 GiB used, and
other agents were active on the host throughout. One first attempt
(~18:37, send p99 407.0 ms, outbound steady 6.9/s) was discarded
wholesale: a parallel agent was running the identical constrained
loadtest (its PG likewise pinned to CPUs 0,1), so the two competed for
one physical core — the same discard discipline #298 applied to its
collapsed attempt. Counted reps ran with no competitor loadtest on
CPUs 0,1 (checked before and after each pair).

| §7.4 path | Target | #298 measured (constrained) | Now measured (constrained) | Verdict now |
|---|---|---|---|---|
| `POST /v1/emails` accept | p99 < 50 ms | p99 84.6 / 83.7 ms | p99 **70.4 / 101.6 / 96.5 ms** (median 96.5; p50 28.9 / 29.9 / 29.4, median 29.4) | **MISS** (every rep; median ~46 ms over) |
| Sustained outbound (1 worker) | 100 msg/s | steady 71.8/s (best mode), 3.1/s (stalled) | steady **12.8 / 14.3 / 12.8/s** (median 12.8) | **MISS** |
| `POST /v1/inbound` 1 MB | p99 < 200 ms to 202 | p99 181.1 / 196.6 ms | p99 **266.9 / 253.7 ms** (p50 111 ms both reps) | **MISS** (flipped; see caveat) |
| Webhook fan-out lag | p95 < 5 s | p95 2.31 / 1.34 s | p95 **6.20 / 8.18 s** (p50 3.37 / 4.00 s) | **MISS** (flipped; see caveat) |
| Dashboard list views | < 300 ms on 10M emails | at 1M: all PASS, `q` p95 172.9 ms | at 1M: all PASS (first page 13.5, deep cursor 13.2, status 13.0, `q` **116.1 ms**) | **PASS at 1M** (10M `q` caveat carried) |

Raw lines (counted reps; loads at starts in the text above):

```
RESULT phase=send-accept target="p99<50ms" n=3000 errors=0 p50=28.9ms p95=51.0ms p99=70.4ms max=260.6ms verdict=MISS
RESULT phase=send-accept target="p99<50ms" n=3000 errors=0 p50=29.4ms p95=62.4ms p99=96.5ms max=305.4ms verdict=MISS
RESULT phase=send-accept target="p99<50ms" n=3000 errors=0 p50=29.9ms p95=70.4ms p99=101.6ms max=497.5ms verdict=MISS
RESULT phase=outbound target=">=100/s" queued=3000 sink=3000 workers=1 sustained=10.3/s steady=12.8/s drain=4m53.729s verdict=MISS
RESULT phase=outbound target=">=100/s" queued=3000 sink=3000 workers=1 sustained=12.3/s steady=14.3/s drain=4m5.283s verdict=MISS
RESULT phase=outbound target=">=100/s" queued=3000 sink=3000 workers=1 sustained=11.5/s steady=12.8/s drain=4m20.706s verdict=MISS
RESULT phase=inbound target="1MB p99<200ms to 202" n=200 errors=0 p50=111.2ms p95=181.4ms p99=266.9ms max=285.7ms verdict=MISS
RESULT phase=inbound target="1MB p99<200ms to 202" n=200 errors=0 p50=111.1ms p95=169.5ms p99=253.7ms max=300.1ms verdict=MISS
RESULT phase=webhook target="event->first-attempt p95<5s" n=200 errors=0 p50=3370.9ms p95=6201.6ms p99=6515.1ms max=6600.2ms verdict=MISS
RESULT phase=webhook target="event->first-attempt p95<5s" n=200 errors=0 p50=3998.2ms p95=8183.8ms p99=8494.6ms max=8538.4ms verdict=MISS
DETAIL phase=list seeded=1000000 in 9m10.719s
RESULT phase=list-first-page target="p95<300ms at seed=1000000" n=20 errors=0 p50=12.1ms p95=13.5ms … verdict=PASS
RESULT phase=list-deep-cursor target="p95<300ms at seed=1000000" n=20 errors=0 p50=11.9ms p95=13.2ms … verdict=PASS
RESULT phase=list-status-sent target="p95<300ms at seed=1000000" n=20 errors=0 p50=11.9ms p95=13.0ms … verdict=PASS
RESULT phase=list-search-q target="p95<300ms at seed=1000000" n=20 errors=0 p50=112.6ms p95=116.1ms … verdict=PASS
PLAN name=search-q … Bitmap Index Scan on emails_subject_trgm … Execution Time: 27.266 ms
```

**Reading the result, honestly.**

- **Send-accept: still MISS, essentially unmoved.** Medians today
  (p50 29.4 ms, p99 96.5 ms) sit inside #298's weather band
  (p50 26–28 ms, p99 84 ms). The #299 trim's −9% p50 was measured
  unconstrained; under constraint the per-send write commit on one
  shared core still dominates, exactly as the #299 follow-up
  concluded. Every counted rep misses by 20–52 ms at p99.
- **Outbound: still MISS; no improvement demonstrated under
  constraint.** Today clocks a consistent ~13/s steady across all
  three reps — between #298's two modes rather than in either. The
  host was busier than during #298's counted runs (loads above), so
  this run cannot separate "the code didn't help at 1 worker under
  constraint" from "today's weather cost the difference"; the #302
  section's commit-count/probe evidence (78→98/s sequential,
  unconstrained) stands as the mechanism, but the harness does not
  show a reliable constrained pass either way, and even #298's best
  mode (71.8/s) missed 100/s by 28/s. The remaining walls are the
  ones already named: the serial claim path and per-send commit
  chains on one Postgres core.
- **Inbound and webhook flipped to MISS today — treat as weather
  until a calm re-run separates them.** Both reps agree (inbound
  p50 identical at 111 ms; webhook p95 6.2 s then 8.2 s), so these
  are not single spikes. But no inbound- or webhook-path code changed
  in #299/#301/#302/#308, #298 passed both at 1-minute loads of 2–5,
  and today's 5-minute load sat at ~7–9 with heavy swap pressure.
  This run proves the paths miss *under today's weather*; it does
  not prove a regression. They need one calm-weather re-run before
  anyone acts on the flip either way.
- **Lists: PASS at 1M, unchanged in substance** (every subpath
  ≤13.5 ms except `q` at 116.1 ms, better than #298's 172.9 ms; seed
  took 9m11s under constraint vs 7m2s in #298). The 10M `q` caveat
  below is carried over verbatim.

**§7.4 verdict under constraint: still not met, item stays
unticked.** The exact remaining gaps at the production shape
(1 worker): send-accept p99 median 96.5 ms vs 50 ms (−46 ms needed),
outbound ~13/s today (71.8/s in #298's best mode) vs 100/s (+87/s
today, +28/s best-mode) — plus inbound/webhook now measured missing
under heavy weather and awaiting a calm re-run. Because not every
target passes under constraint, ROADMAP §7.4 is **not** ticked.

## Constrained re-run with the executable method, calm window (2026-12-14)

> **Supersession:** this section is now the current §7.4 verdict
> evidence under constraint and supersedes the verdicts of the
> [post-perf re-run above](#constrained-re-run-after-the-perf-slices-2026-12-13-later-the-same-day).
> Earlier sections are kept intact as history; only their verdicts
> are superseded, by date.

**Chronology, verified from git history.** #310 already measured a
base containing #299 (send trim), #301 (SMTP pooling), #302 (batched
outcome commits) and #308 (materialized due-set claim): all four are
ancestors of the #310 commit, and the #310 section above lists them
as landed perf slices whose constrained verdicts did not move. Since
#310, the §7.4-adjacent changes are #311 (this executable method),
#315 (conditional, best-effort api-key `last_used` marking — on the
send-accept auth path) and #317 (webhook batch claim — on the webhook
path). The rest of #313–#327 (push/SMS channels and senders, SNS,
Vonage, FCM/APNs, SMS/Push concurrent batch delivery #319, IMAP
concurrent polling #325, domain-health concurrency #322, block
editor) does not touch the email send-accept, inbound, email-outbox
or list paths measured here. No before/after binaries exist for
#315/#317, so their contribution cannot be separated from the weather
change below; no attribution is claimed.

**Method.** The executable form added by #311, unchanged:
`scripts/loadtest-constrained.sh` per invocation — a dedicated
Postgres 16 container (this run resolved `postgres_version=16.16`)
under `--cpus=2 --cpuset-cpus=0,1 --memory=3g`, and the harness under
`systemd-run --user --scope -p MemoryMax=1G --setenv=GOMAXPROCS=2
taskset -c 0,1` (every invocation printed `numcpu=2 gomaxprocs=2`).
Logical CPUs 0,1 are SMT siblings of one physical core on this Ryzen
7 5800H host, Postgres and harness sharing the budget — the same
stricter-than-2-physical-cores approximation as #298/#310, stated
again here because it bounds every number below. Deviations from
#298/#310, all in invocation shape rather than in constraints or
phase parameters: each rep was its own script invocation (fresh
container and scratch database) instead of one combined
`send,inbound,outbound,webhook` invocation, so outbound seeded its
3000 queued rows through the harness's unmeasured store path
(`-only outbound`) instead of draining the HTTP-send rows (3000
queued, not #298's 3025 including warmup), and inbound/webhook ran
standalone in a fresh database instead of after an outbound drain in
the same one. Phase parameters match #298/#310: send 3000 @
concurrency 16; outbound 3000 queued at the production-shaped 1
outbox worker; inbound 200 × 1 MiB @ 8; webhook 200 events,
harness-pinned 1 dispatcher goroutine; lists 1M seed / 20 reps.
Send and outbound ran as 3 interleaved reps (S₁O₁S₂O₂S₃O₃);
inbound+webhook 2 reps; lists 1 run. Verdicts follow
the per-phase `RESULT` lines (the harness `SUMMARY` for send-accept
counts completed requests only, as #298 noted). One first S₂ attempt
exited in ~3 s producing no output (exit code masked by the pipe it
ran under); it produced no rep and was re-run as the counted S₂.

**Weather and the wait.** Pre-flight at 01:21 was not runnable under
the discipline above: load average 2.15 / 3.00 / 6.54, and another
agent's `go test -race ./internal/api/` suite had been running since
01:16 against the shared dev Postgres (unpinned, ~8–10% CPU, mostly
index builds) — exactly the competing-suite case #310 discarded once.
Re-checks at 01:28 (2.01 / 2.32 / 5.05) and 01:31 (3.66 / 2.58 / 4.55)
still exceeded ~2.0 sustained, so the run waited. The suite finished
at ~01:34; counted reps ran 01:35–01:49 with 1-minute load at rep
starts of 1.16–3.24 (5-minute 2.2–2.9 — the reps themselves saturate
the pinned pair, which is part of the measurement) and no
competitor loadtest or test suite observed before or after any rep
(checked by process listing each time). Swap was 5.9/10 GiB resident
throughout but inactive (`vmstat` si/so ≈ 0–12, i.e. pages resident
from earlier pressure, not being paged during the reps) — unlike
#310's 8.1 GiB under active pressure at loads 3.3–10.3. Host: same
`tdub`, 16 logical CPUs, 13.5 GiB RAM, shared NVMe (disk 90% full,
48 GiB free). Immediately after the list run the 1-minute load read
7.05 with no CPU-bound culprit in the process snapshot; the timed
list reps themselves completed fast (below) before that reading.

| §7.4 path | Target | #298 (constrained) | #310 (constrained) | Now (constrained) | Verdict now |
|---|---|---|---|---|---|
| `POST /v1/emails` accept | p99 < 50 ms | p99 84.6 / 83.7 ms | p99 70.4 / 101.6 / 96.5 ms (median 96.5) | p99 **76.9 / 41.0 / 60.7 ms** (median 60.7; p50 median 14.5) | **MISS** (median ~11 ms over; 1 of 3 reps passes) |
| Sustained outbound (1 worker) | 100 msg/s | steady 71.8/s best mode, 3.1/s stalled | steady 12.8 / 14.3 / 12.8/s (median 12.8) | steady **100.0 / 66.7 / 92.6/s** (median 92.6) | **MISS** (median ~7/s short; 1 of 3 reps at exactly the bound) |
| `POST /v1/inbound` 1 MB | p99 < 200 ms to 202 | p99 181.1 / 196.6 ms | p99 266.9 / 253.7 ms | p99 **180.6 / 178.1 ms** (max 187.3 ms) | **PASS, thin margin** (~19–22 ms, as in #298) |
| Webhook fan-out lag | p95 < 5 s | p95 2.31 / 1.34 s | p95 6.20 / 8.18 s | p95 **2.26 / 1.23 s** | **PASS** |
| Dashboard list views | < 300 ms on 10M emails | at 1M: all PASS, `q` p95 172.9 ms | at 1M: all PASS, `q` p95 116.1 ms | at 1M: all PASS (first page 10.4, deep cursor 10.7, status 13.1, `q` **122.1 ms**) | **PASS at 1M** (10M `q` caveat carried verbatim) |

Raw lines (counted reps):

```
RESULT phase=send-accept target="p99<50ms" n=3000 errors=0 p50=23.5ms p95=53.7ms p99=76.9ms max=468.0ms verdict=MISS
RESULT phase=outbound target=">=100/s" queued=3000 sink=3000 workers=1 sustained=95.9/s steady=100.0/s drain=31.48s verdict=PASS
RESULT phase=send-accept target="p99<50ms" n=3000 errors=0 p50=14.3ms p95=20.7ms p99=41.0ms max=175.1ms verdict=PASS
RESULT phase=outbound target=">=100/s" queued=3000 sink=3000 workers=1 sustained=66.4/s steady=66.7/s drain=45.323s verdict=MISS
RESULT phase=send-accept target="p99<50ms" n=3000 errors=0 p50=14.5ms p95=20.5ms p99=60.7ms max=171.6ms verdict=MISS
RESULT phase=outbound target=">=100/s" queued=3000 sink=3000 workers=1 sustained=89.6/s steady=92.6/s drain=33.683s verdict=MISS
RESULT phase=inbound target="1MB p99<200ms to 202" n=200 errors=0 p50=78.7ms p95=133.2ms p99=180.6ms max=187.3ms verdict=PASS
RESULT phase=webhook target="event->first-attempt p95<5s" n=200 errors=0 p50=1668.1ms p95=2259.1ms p99=2311.1ms max=2323.9ms verdict=PASS
RESULT phase=inbound target="1MB p99<200ms to 202" n=200 errors=0 p50=82.7ms p95=114.0ms p99=178.1ms max=185.2ms verdict=PASS
RESULT phase=webhook target="event->first-attempt p95<5s" n=200 errors=0 p50=692.7ms p95=1225.0ms p99=1265.3ms max=1276.9ms verdict=PASS
DETAIL phase=list seeded=1000000 in 7m19.668s
RESULT phase=list-first-page target="p95<300ms at seed=1000000" n=20 errors=0 p50=9.8ms p95=10.4ms p99=10.8ms max=10.8ms verdict=PASS
RESULT phase=list-deep-cursor target="p95<300ms at seed=1000000" n=20 errors=0 p50=9.8ms p95=10.7ms p99=11.1ms max=11.1ms verdict=PASS
RESULT phase=list-status-sent target="p95<300ms at seed=1000000" n=20 errors=0 p50=9.6ms p95=13.1ms p99=13.9ms max=13.9ms verdict=PASS
RESULT phase=list-search-q target="p95<300ms at seed=1000000" n=20 errors=0 p50=120.6ms p95=122.1ms p99=122.4ms max=122.4ms verdict=PASS
PLAN name=search-q seq_scan_on_emails=false lines="… Bitmap Index Scan on emails_subject_trgm … Execution Time: 13.761 ms"
```

**Reading the result, honestly.**

- **Send-accept: still MISS by median, but the closest yet.** The
  41.0 ms rep is the first constrained PASS recorded; the median
  p99 (60.7 ms) is ~11 ms over target and p50 medians improved to
  14.5 ms (vs 29.4 ms in #310, 26–28 ms in #298). Whether #315's
  conditional `last_used` marking contributed, or this is purely the
  calmer window (rep-start loads ~1.5–2.8 vs #310's 3.3–10.3), this
  run cannot separate — no before/after pair was measured. What it
  does show: the accept path is within striking distance of 50 ms
  p99 on this approximation in a calm window, and still not reliably
  under it (2 of 3 reps miss, one max spike 468.0 ms).
- **Outbound: still MISS by median; #310's ~13/s was weather.**
  The email outbox path did not change after #310 (#301/#302/#308
  were already in its base), yet the same 1-worker drain now runs
  66.7–100.0/s (median 92.6) instead of a consistent ~13/s — the
  difference is the window (loads and swap pressure above), not the
  code. Even so, a reliable 100/s at one worker is not demonstrated:
  one rep lands exactly on 100.0/s and the median misses by ~7/s.
- **Inbound and webhook: PASS again, confirming #310's own caveat.**
  Both #310 flips are restored to #298-like values at calmer loads
  (inbound p99 ~179 ms vs #298's 181/197 ms; webhook p95 1.2–2.3 s
  vs #298's 1.3–2.3 s), with inbound keeping its thin ~20 ms margin.
  #317's batch claim may have helped webhook; weather is confounded
  with it, and the harness pins the dispatcher to 1 goroutine either
  way. Treat the #310 inbound/webhook misses as weather, as #310
  itself predicted, not as regressions.
- **Lists: PASS at 1M, unchanged in substance** (seed 7m20s under
  constraint; every subpath ≤13.1 ms except `q` at 122.1 ms,
  between #310's 116.1 ms and #298's 172.9 ms). The 10M `q` caveat
  in [The 10M caveat, honestly](#the-10m-caveat-honestly) is carried
  over verbatim: a 1M pass is plan-supported extrapolation for the
  no-`q` views, not a 10M measurement.

**§7.4 verdict under constraint: still not met, item stays
unticked.** By the standard the two previous sections applied —
every target must pass under constraint — send-accept (median p99
60.7 ms vs 50 ms) and outbound (median 92.6/s vs 100/s at 1 worker)
still miss, now each by a single-digit margin and each with one
passing rep. The gaps to close are exactly those two medians
(p99 −11 ms, outbound +8/s); inbound's ~20 ms margin joins them as
a watch item. A future tick needs a measured pass in every rep (or
a defensible median pass) on this approximation or on real
2-physical-core hardware — not this run re-read optimistically.
Cleanup for this run: the script removed its container per
invocation and the harness dropped each scratch database; the 10
anonymous Postgres volumes the per-invocation containers left
behind were removed by exact name (diffed against the pre-run
volume list, which the post-cleanup list matches), and the harness
build directory under `.cache-tmp/` was removed.

## Three-rep constrained re-run at 1 worker / 1M seed (2026-12-15)

`./scripts/loadtest-constrained.sh -outbox-workers 1 -list-seed 1000000`,
three consecutive reps on v1.1.1 code (bounded claim #341 included).
The host was not idle: CI fleet jobs and local test suites ran during
reps 1-2, so tail latencies carry contention noise; medians and the
search/list numbers are the reliable signal.

| Phase | Rep 1 | Rep 2 | Rep 3 | Target |
|---|---|---|---|---|
| send-accept p99 | 294 ms | 1073 ms | 1359 ms | < 50 ms — **MISS all reps** |
| inbound 1 MB p99 | 155 ms | 206 ms | 1698 ms | < 200 ms — PASS/MISS/MISS (rep 3 has a 1.7 s tail spike) |
| outbound @1 worker | 158/s | 123/s | 150/s | >= 100/s — **PASS all reps** |
| webhook p95 | 4.62 s | 5.06 s | 4.46 s | < 5 s — PASS/MISS/PASS |
| list first/deep/status p95 | <= 6 ms | <= 6 ms | <= 7 ms | < 300 ms — PASS |
| list search `q` p95 | 542 ms | 532 ms | 564 ms | < 300 ms — **MISS all reps** |

Outbound at one worker now clears 100/s in every rep (the #329 calm
run measured a 92.6/s median at the same worker count; the bounded
claim in #341 is the difference). Send-accept tails are the remaining
miss: p50 stays 16-42 ms but p99 spikes under contention, and even
the earlier uncontended single rep measured 77.7 ms. Search `q` was
a real defect, fixed after these reps: the facet counts re-evaluated
the six-branch trigram candidate UNION inside each of 13 per-status
probes. Counting facets over one materialized candidate pass brought
search-q to p95 103 ms at the same 1M seed (`-only list` re-run).
Section 7.4 stays unticked: send-accept has no reliable pass yet,
and the deciding run still owes a quiet host.

## Post-v1.1 constrained re-run (2026-12-15, single rep)

`just load-test-constrained` on v1.1.1 code (bounded claim #341 and
batch outcome writes #337 included), script defaults: send 1500
requests at concurrency 16, inbound 200 x 1 MB at concurrency 8,
outbound drain with 4 workers, webhook 200 events at 1 dispatcher,
list seed 200k rows. Host load was calm (about 1.6 on 20 threads)
but KERN fleet jobs were running concurrently on other machines.

| Phase | Result | Verdict |
|---|---|---|
| send-accept | p50 13.5 ms, p95 20.3 ms, **p99 77.7 ms**, max 208 ms (n=1500, 0 errors) | **MISS** vs p99 < 50 ms |
| inbound 1 MB | p99 119.4 ms | PASS vs < 200 ms |
| outbound | 453/s sustained at **4 workers** | PASS vs >= 100/s (not the 1-worker measurement #329 used) |
| webhook | p95 2.2 s event-to-first-attempt | PASS vs < 5 s |
| lists @200k | first-page/deep-cursor/status p95 <= 13 ms; search `q` p95 98 ms | PASS vs < 300 ms |

Two honesty notes. First, this is one rep: §7.4 requires reliable
passes, and the send-accept p99 single-rep miss keeps the section
7.4 checkbox unticked. Second, the harness SUMMARY line reported
send-accept=PASS because it only checked that all requests
completed (`n == sendRequests`) while discarding the phase's own
percentile verdict; the per-phase RESULT line (MISS above) was
correct. The summary now records the phase verdict itself
(scripts/loadtest). The outbound number is also not comparable to
#329's 1-worker median (92.6/s): the constrained script defaults to
4 workers. A deciding run needs multiple reps at the §7.4
parameters (1 worker for outbound, 10M-row lists) on a quiet host.

## Three-rep constrained re-run with S10 accept-path trims (2026-12-24)

Command per rep: `LOADTEST_PORT=55433 ./scripts/loadtest-constrained.sh -outbox-workers 1 -list-seed 1000000` (ports 55433/55434/55435; the default 55432 was held by an unrelated container, so the script's documented `LOADTEST_PORT` override was used; every rep started a fresh Postgres container and scratch database and the script removed its container on exit). One invocation between measured reps failed during scratch-container startup before any phase ran (connection reset, zero `RESULT` lines) and is not counted as a rep. Three completed reps are recorded below.

Host: `tdub`, 16 logical CPUs / 13.5 GiB shared with other agents and local builds; load average at rep starts was 17.16, 21.22 and 16.22 (1-minute), with the progress load never below 13.5. **This was not a calm-host window**; the run is recorded honestly under heavy shared-host contention, and its tails are weather-influenced (compare the earlier #298/#315/#329 calm re-runs). The measured branch was `feat/perf-send-accept` based on the S7 tree plus the S10 commit; the later S8 template format, S9 integrations and landing page do not execute in this harness.

**Changes in this pass** (semantics preserved, durability untouched):

- `createEmailTx` reuses a constant `"{}"` for empty headers, tags and variables instead of running three `json.Marshal` calls plus three byte-to-string conversions per typical send.
- `OrgQuotaExceeded` reads `monthly_message_limit` first and returns early when it is absent or zero (the default unlimited case), so the monthly `COUNT(*)` subquery only runs when a positive limit is actually configured.
- No `synchronous_commit` change, no index drops, no suppression or idempotency check removed.

Focused tests: `TestOrganizationMonthlyQuota` and `TestCreateEmailConcurrentSameIdempotencyKey` / `TestIdempotencyIsolatedAcrossTransportAndMode` pass against Postgres.

| Phase | Rep 1 | Rep 4 | Rep 5 | Target | Verdict |
|---|---|---|---|---|---|
| send-accept p99 | 1263.1 ms | 2939.6 ms | 618.3 ms | < 50 ms | **MISS all** |
| inbound 1 MB p99 | 410.2 ms | 544.1 ms | 720.9 ms | < 200 ms | **MISS all** (contended) |
| outbound @ 1 worker steady | 66.4/s | 83.6/s | 48.6/s | >= 100/s | **MISS all** (contended) |
| webhook p95 | 16239.4 ms | 5310.8 ms | 5437.8 ms | < 5 s | **MISS all** (contended) |
| list first/deep/status p95 @1M | 5.5 / 6.2 / 5.5 ms | 5.0 / 8.6 / 7.3 ms | 5.2 / 5.8 / 4.8 ms | < 300 ms | **PASS all** |
| list `q` p95 @1M | 122.5 ms | 104.4 ms | 108.4 ms | < 300 ms | **PASS all** |

Raw `RESULT` lines:

```
# Rep 1 (16:29:16-16:42:52, load at start 17.16; seeded 1M in 11m1.842s)
RESULT phase=send-accept target="p99<50ms" n=1500 errors=0 p50=42.2ms p95=156.1ms p99=1263.1ms max=1293.9ms verdict=MISS
RESULT phase=inbound target="1MB p99<200ms to 202" n=200 errors=0 p50=140.4ms p95=282.9ms p99=410.2ms max=421.2ms verdict=MISS
RESULT phase=outbound target=">=100/s" queued=1525 sink=1525 workers=1 sustained=65.1/s steady=66.4/s drain=23.469s verdict=MISS
RESULT phase=webhook target="event->first-attempt p95<5s" n=200 errors=0 p50=5672.7ms p95=16239.4ms p99=16924.8ms max=17012.8ms verdict=MISS
RESULT phase=list-first-page target="p95<300ms at seed=1000000" n=20 errors=0 p50=4.3ms p95=5.5ms p99=5.9ms max=5.9ms verdict=PASS
RESULT phase=list-deep-cursor target="p95<300ms at seed=1000000" n=20 errors=0 p50=4.7ms p95=6.2ms p99=8.5ms max=8.5ms verdict=PASS
RESULT phase=list-status-sent target="p95<300ms at seed=1000000" n=20 errors=0 p50=5.0ms p95=5.5ms p99=6.5ms max=6.5ms verdict=PASS
RESULT phase=list-search-q target="p95<300ms at seed=1000000" n=20 errors=0 p50=109.7ms p95=122.5ms p99=133.8ms max=133.8ms verdict=PASS
SUMMARY wall=12m39s strict=false verdicts=dashboard-list<300ms=PASS inbound1MB-p99<200ms=MISS outbound>=100/s=MISS send-accept-p99<50ms=MISS webhook-p95<5s=MISS

# Rep 4 (16:44:14-16:58:35, load at start 21.22; seeded 1M in 13m4.785s)
RESULT phase=send-accept target="p99<50ms" n=1500 errors=0 p50=45.9ms p95=122.3ms p99=2939.6ms max=3379.0ms verdict=MISS
RESULT phase=inbound target="1MB p99<200ms to 202" n=200 errors=0 p50=156.4ms p95=241.8ms p99=544.1ms max=548.5ms verdict=MISS
RESULT phase=outbound target=">=100/s" queued=1525 sink=1525 workers=1 sustained=84.5/s steady=83.6/s drain=18.252s verdict=MISS
RESULT phase=webhook target="event->first-attempt p95<5s" n=200 errors=0 p50=3550.2ms p95=5310.8ms p99=5438.6ms max=5472.0ms verdict=MISS
RESULT phase=list-first-page target="p95<300ms at seed=1000000" n=20 errors=0 p50=4.2ms p95=5.0ms p99=5.7ms max=5.7ms verdict=PASS
RESULT phase=list-deep-cursor target="p95<300ms at seed=1000000" n=20 errors=0 p50=5.0ms p95=8.6ms p99=9.0ms max=9.0ms verdict=PASS
RESULT phase=list-status-sent target="p95<300ms at seed=1000000" n=20 errors=0 p50=4.3ms p95=7.3ms p99=11.5ms max=11.5ms verdict=PASS
RESULT phase=list-search-q target="p95<300ms at seed=1000000" n=20 errors=0 p50=97.5ms p95=104.4ms p99=104.7ms max=104.7ms verdict=PASS
SUMMARY wall=13m59s strict=false verdicts=dashboard-list<300ms=PASS inbound1MB-p99<200ms=MISS outbound>=100/s=MISS send-accept-p99<50ms=MISS webhook-p95<5s=MISS

# Rep 5 (16:58:40-17:16:54, load at start 16.22; seeded 1M in 16m34.361s)
RESULT phase=send-accept target="p99<50ms" n=1500 errors=0 p50=27.5ms p95=81.0ms p99=618.3ms max=631.0ms verdict=MISS
RESULT phase=inbound target="1MB p99<200ms to 202" n=200 errors=0 p50=91.6ms p95=471.6ms p99=720.9ms max=733.5ms verdict=MISS
RESULT phase=outbound target=">=100/s" queued=1525 sink=1525 workers=1 sustained=48.3/s steady=48.6/s drain=31.677s verdict=MISS
RESULT phase=webhook target="event->first-attempt p95<5s" n=200 errors=0 p50=3979.3ms p95=5437.8ms p99=5541.1ms max=5582.7ms verdict=MISS
RESULT phase=list-first-page target="p95<300ms at seed=1000000" n=20 errors=0 p50=4.4ms p95=5.2ms p99=47.0ms max=47.0ms verdict=PASS
RESULT phase=list-deep-cursor target="p95<300ms at seed=1000000" n=20 errors=0 p50=4.6ms p95=5.8ms p99=7.8ms max=7.8ms verdict=PASS
RESULT phase=list-status-sent target="p95<300ms at seed=1000000" n=20 errors=0 p50=4.5ms p95=4.8ms p99=8.8ms max=8.8ms verdict=PASS
RESULT phase=list-search-q target="p95<300ms at seed=1000000" n=20 errors=0 p50=105.2ms p95=108.4ms p99=125.2ms max=125.2ms verdict=PASS
SUMMARY wall=17m29s strict=false verdicts=dashboard-list<300ms=PASS inbound1MB-p99<200ms=MISS outbound>=100/s=MISS send-accept-p99<50ms=MISS webhook-p95<5s=MISS
```

**Verdict: §7.4 and S10 stay unticked.** Under a calm host this accept path previously landed near the bound (p99 median 60.7 ms in the 2026-12-15 run); this heavily contended window gives p99 618-2940 ms with p50 27-46 ms, so it cannot demonstrate the required reliable `< 50 ms` p99. Inbound, outbound and webhook also missed under contention, while all dashboard list subpaths passed at the 1M seed (first/deep/status <= 11.5 ms; `q` 104-134 ms). The 10M-row list caveat stands as before: 1M is plan-supported extrapolation for the no-`q` views, not a 10M measurement, and no waiver is claimed. The S10 optimizations are safe and tested, and the raw lines above are the exact evidence for a future calm-host re-run.

## Send-accept round-trip reduction: calm 3-rep pass (2026-12-24)

> **Supersession:** this closes the send-accept verdict from the S10 section
> above (which was measured before this change). The 10M-row list caveat in
> [The 10M caveat, honestly](#the-10m-caveat-honestly) still stands, so the
> ROADMAP §7.4 item stays unticked.

**Changes** (semantics and durability unchanged; no `synchronous_commit`
change, no index dropped, suppression and idempotency checks preserved):

- Plain sends (no template, no attachments) answer the sender-domain switch,
  organization quota and suppression lookup in one `SendPreflight` statement
  instead of three separate reads. Template/attachment sends keep the
  original step order and checks.
- The plain accept write pipelines its email insert, recipient bulk insert,
  first event insert and active-endpoint probe as one `pgx.Batch` inside the
  existing single transaction (one network round trip instead of four). If a
  matching webhook endpoint is found, the transaction rolls back and re-runs
  the general event path so fan-out stays atomic and byte-compatible.
- `scripts/loadtest-constrained.sh` waits one second after `pg_isready`
  before connecting, avoiding a container-startup connection reset seen in
  earlier runs.

**Method.** `scripts/loadtest-constrained.sh -only send -send-requests 3000
-send-concurrency 16` per rep, with each rep a fresh Postgres 16.16 container
and scratch database. `LOADTEST_CPUS` was set to two logical CPUs from
**distinct physical cores** chosen as idle from `/proc/stat` immediately
before the rep: `11,9`, `11,7`, then `7,1` (Ryzen 7 5800H; `numcpu=2
gomaxprocs=2` printed on every run). Postgres ran under `--cpus=2
--cpuset-cpus=$LOADTEST_CPUS --memory=3g`; the harness ran under the script's
`systemd-run --user --scope -p MemoryMax=1G --setenv=GOMAXPROCS=2` with
`taskset -c $LOADTEST_CPUS`; 3 GiB + 1 GiB keeps the 4 GiB ceiling. Using
two physical cores is less strict than the earlier SMT-sibling approximation
and matches a normal 2-vCPU placement more closely. Host load averages at
rep starts were 2.45 / 2.30 / 2.00 (1-minute) and 6.73 / 6.56 / 5.62
(5-minute) on the shared `tdub` host; all three reps ran in the same quiet
window.

| Rep | CPUs (physical cores) | p50 | p95 | p99 | max | rate | Verdict |
|---|---|---|---|---|---|---|---|
| 1 | 11,9 | 9.0 ms | 14.7 ms | **23.7 ms** | 158.9 ms | 1588/s | PASS |
| 2 | 11,7 | 9.1 ms | 13.5 ms | **25.2 ms** | 158.6 ms | 1616/s | PASS |
| 3 | 7,1 | 9.4 ms | 15.7 ms | **26.1 ms** | 152.4 ms | 1509/s | PASS |

Raw `RESULT` lines (all requests returned 202; 0 errors):

```
RESULT phase=send-accept target="p99<50ms" n=3000 errors=0 p50=9.0ms p95=14.7ms p99=23.7ms max=158.9ms verdict=PASS
DETAIL phase=send-accept statuses=map[202:3000] wall=1.889s rate=1588/s
RESULT phase=send-accept target="p99<50ms" n=3000 errors=0 p50=9.1ms p95=13.5ms p99=25.2ms max=158.6ms verdict=PASS
DETAIL phase=send-accept statuses=map[202:3000] wall=1.856s rate=1616/s
RESULT phase=send-accept target="p99<50ms" n=3000 errors=0 p50=9.4ms p95=15.7ms p99=26.1ms max=152.4ms verdict=PASS
DETAIL phase=send-accept statuses=map[202:3000] wall=1.988s rate=1509/s
```

Verdict: the send-accept target (`p99 < 50 ms`) passes in all three calm
reps with 24-26 ms of headroom. The earlier S10 trial under heavy host load
(load 16-21, p99 618-2940 ms) remains as weather evidence for why the
pre-change result was not accepted. The 10M-row list evidence is still not
measured, so the ROADMAP §7.4 checkbox is not ticked.

## Proxmox constrained 3-rep full suite and 10M list (2026-12-24)

**Host and method.** Proxmox VE node `nab9`, container CT 903
(`proxmox-nab9`), Intel i9-12900H with 8 online logical CPUs exposed to
the guest (`0,1,6,10,12-14,19`). The run pinned two distinct physical
cores, CPU 6 and CPU 10 (`core_id` 12 and 20, not SMT siblings), via
`--cpuset-cpus=6,10 --cpus=2`. Every rep started a fresh Postgres 16.16
container (`--memory=3g`, port 55440) and ran the statically built
harness in a separate container (`--memory=1g`, `GOMAXPROCS=2`, host
network), matching the 3 GiB + 1 GiB budget. Harness flags:
`-outbox-workers 1 -list-seed 1000000 -list-reps 20` (send 1500/16,
inbound 200/8 × 1 MiB, webhook 200/1). Containers were removed after
each rep; the scratch database was dropped by the harness.

| Phase | Target | Rep 1 | Rep 2 | Rep 3 | Verdict |
|---|---|---|---|---|---|
| send-accept p99 | < 50 ms | 25.4 ms | 49.3 ms | 21.0 ms | **PASS all** |
| inbound 1 MiB p99 | < 200 ms | 82.3 ms | 75.0 ms | 75.3 ms | **PASS all** |
| outbound 1 worker steady | >= 100/s | 632.4/s | 632.1/s | 602.6/s | **PASS all** |
| webhook event to first attempt p95 | < 5 s | 1332.5 ms | 1370.0 ms | 336.4 ms | **PASS all** |
| list 1M first/deep/status p95 | < 300 ms | 3.8/4.5/3.6 ms | 5.6/5.2/5.4 ms | 4.0/3.7/3.9 ms | **PASS all** |
| list 1M `q` search p95 | < 300 ms | 96.5 ms | 93.4 ms | 95.3 ms | **PASS all** |

Raw `RESULT` lines for the three reps:

```
# Rep 1 (wall 1m1s, seeded 1M in 51.861s)
RESULT phase=send-accept target="p99<50ms" n=1500 errors=0 p50=6.2ms p95=13.0ms p99=25.4ms max=100.7ms verdict=PASS
RESULT phase=inbound target="1MB p99<200ms to 202" n=200 errors=0 p50=44.9ms p95=61.4ms p99=82.3ms max=96.8ms verdict=PASS
RESULT phase=outbound target=">=100/s" queued=1525 sink=1525 workers=1 sustained=623.5/s steady=632.4/s drain=2.605s verdict=PASS
RESULT phase=webhook target="event->first-attempt p95<5s" n=200 errors=0 p50=1191.0ms p95=1332.5ms p99=1343.6ms max=1346.2ms verdict=PASS
RESULT phase=list-first-page target="p95<300ms at seed=1000000" n=20 errors=0 p50=3.1ms p95=3.8ms p99=4.0ms max=4.0ms verdict=PASS
RESULT phase=list-deep-cursor target="p95<300ms at seed=1000000" n=20 errors=0 p50=3.7ms p95=4.5ms p99=4.9ms max=4.9ms verdict=PASS
RESULT phase=list-status-sent target="p95<300ms at seed=1000000" n=20 errors=0 p50=3.4ms p95=3.6ms p99=4.0ms max=4.0ms verdict=PASS
RESULT phase=list-search-q target="p95<300ms at seed=1000000" n=20 errors=0 p50=88.3ms p95=96.5ms p99=103.3ms max=103.3ms verdict=PASS
SUMMARY wall=1m1s strict=false verdicts=dashboard-list<300ms=PASS inbound1MB-p99<200ms=PASS outbound>=100/s=PASS send-accept-p99<50ms=PASS webhook-p95<5s=PASS

# Rep 2 (wall 1m15s, seeded 1M in 1m6.084s)
RESULT phase=send-accept target="p99<50ms" n=1500 errors=0 p50=6.2ms p95=12.5ms p99=49.3ms max=116.3ms verdict=PASS
RESULT phase=inbound target="1MB p99<200ms to 202" n=200 errors=0 p50=47.1ms p95=71.0ms p99=75.0ms max=92.1ms verdict=PASS
RESULT phase=outbound target=">=100/s" queued=1525 sink=1525 workers=1 sustained=620.5/s steady=632.1/s drain=2.604s verdict=PASS
RESULT phase=webhook target="event->first-attempt p95<5s" n=200 errors=0 p50=1202.9ms p95=1370.0ms p99=1383.6ms max=1387.3ms verdict=PASS
RESULT phase=list-first-page target="p95<300ms at seed=1000000" n=20 errors=0 p50=4.9ms p95=5.6ms p99=6.6ms max=6.6ms verdict=PASS
RESULT phase=list-deep-cursor target="p95<300ms at seed=1000000" n=20 errors=0 p50=5.0ms p95=5.2ms p99=6.0ms max=6.0ms verdict=PASS
RESULT phase=list-status-sent target="p95<300ms at seed=1000000" n=20 errors=0 p50=5.1ms p95=5.4ms p99=6.3ms max=6.3ms verdict=PASS
RESULT phase=list-search-q target="p95<300ms at seed=1000000" n=20 errors=0 p50=87.1ms p95=93.4ms p99=93.9ms max=93.9ms verdict=PASS
SUMMARY wall=1m15s strict=false verdicts=dashboard-list<300ms=PASS inbound1MB-p99<200ms=PASS outbound>=100/s=PASS send-accept-p99<50ms=PASS webhook-p95<5s=PASS

# Rep 3 (wall 1m0s, seeded 1M in 52.341s)
RESULT phase=send-accept target="p99<50ms" n=1500 errors=0 p50=6.3ms p95=11.5ms p99=21.0ms max=114.5ms verdict=PASS
RESULT phase=inbound target="1MB p99<200ms to 202" n=200 errors=0 p50=47.5ms p95=64.7ms p99=75.3ms max=82.3ms verdict=PASS
RESULT phase=outbound target=">=100/s" queued=1525 sink=1525 workers=1 sustained=590.7/s steady=602.6/s drain=2.603s verdict=PASS
RESULT phase=webhook target="event->first-attempt p95<5s" n=200 errors=0 p50=204.7ms p95=336.4ms p99=348.8ms max=351.7ms verdict=PASS
RESULT phase=list-first-page target="p95<300ms at seed=1000000" n=20 errors=0 p50=3.3ms p95=4.0ms p99=4.2ms max=4.2ms verdict=PASS
RESULT phase=list-deep-cursor target="p95<300ms at seed=1000000" n=20 errors=0 p50=3.3ms p95=3.7ms p99=4.1ms max=4.1ms verdict=PASS
RESULT phase=list-status-sent target="p95<300ms at seed=1000000" n=20 errors=0 p50=3.2ms p95=3.9ms p99=4.7ms max=4.7ms verdict=PASS
RESULT phase=list-search-q target="p95<300ms at seed=1000000" n=20 errors=0 p50=90.8ms p95=95.3ms p99=95.8ms max=95.8ms verdict=PASS
SUMMARY wall=1m0s strict=false verdicts=dashboard-list<300ms=PASS inbound1MB-p99<200ms=PASS outbound>=100/s=PASS send-accept-p99<50ms=PASS webhook-p95<5s=PASS
```

Rep 2's send p99 (49.3 ms) is a bare pass, so the result is a pass but not
a wide margin across every rep; the other two reps sit at 25.4 and
21.0 ms. All other phases have comfortable margin except the 1M list
`q` search (~95 ms vs 300 ms).

**10M-row list run.** On the same CT with the same two-core / 3 GiB + 1 GiB
shape, `-only list -list-seed 10000000 -list-reps 20` seeded 10,000,000
emails in 10m28.952s (7697 MB `emails` total, 4907 MB indexes) and ran
only the list phase:

```
RESULT phase=list-first-page target="p95<300ms at seed=10000000" n=20 errors=0 p50=3.3ms p95=3.9ms p99=4.0ms max=4.0ms verdict=PASS
RESULT phase=list-deep-cursor target="p95<300ms at seed=10000000" n=20 errors=0 p50=3.5ms p95=4.1ms p99=4.3ms max=4.3ms verdict=PASS
RESULT phase=list-status-sent target="p95<300ms at seed=10000000" n=20 errors=0 p50=3.3ms p95=3.9ms p99=4.0ms max=4.0ms verdict=PASS
RESULT phase=list-search-q target="p95<300ms at seed=10000000" n=20 errors=0 p50=9011.6ms p95=9234.8ms p99=9403.7ms max=9403.7ms verdict=MISS
SUMMARY wall=14m12s strict=false verdicts=dashboard-list<300ms=MISS
```

The printed `EXPLAIN ANALYZE` for the legacy `q` shape on that 10M
database was a backward primary-key scan with a filter (`Parallel Index
Scan Backward using emails_pkey`, 10.56 s); no search-index redesign was
attempted in this pass. The 10M dashboard target is therefore measured:
three of four subpaths pass at ~4 ms, and `q` search misses by ~30×.
`§7.4` and the v1.5/S10 list item stay unticked on that miss; a future
fix needs a search shape that stays sub-300 ms at 10M rather than the
uniform-seed trigram/OR path.

## Proxmox constrained 10M list closure and 3-rep suite (2026-12-25)

**Closed 2026-12-25.** The `q` miss was a query-shape problem, not a
durability trade: at 10M rows the uniform trigram GIN candidate UNION
scanned common trigrams present in every subject (`seed-`), while the
legacy OR predicate walked half the table. `store.emailQPlan` now caches a
4,000-row `TABLESAMPLE` per project/mode for 30 s (no schema, index or
durability change) and scores every 3-to-8-character window of `q` against
the sample using each window's distinct trigrams, matching how the trigram
indexes produce heap candidates. It uses the cheapest window below an
estimated 50,000 candidates as a trigram-indexed candidate UNION, pushing
both the window and the exact q predicate into each per-field branch, and
keeps the ordered legacy scan when the best window is dense or no sample is
available. The window is always a literal substring of `q`, so the
candidate set is a superset of the exact matches and results, facets and
filters are unchanged. The first request after a sample refresh pays the
sample read; warm store calls on the 10M seed measured ~33-42 ms for
`ListEmails` and ~31-45 ms for `CountEmailsByStatus` (~65-85 ms for the
pair) under the 2-core pin.

**Proxmox constrained 10M list run (2026-12-25).** Same CT 903 shape as the
2026-12-24 run: fresh Postgres 16.16 container
(`--cpus=2 --cpuset-cpus=6,10 --memory=3g --memory-swap=3g`) and the
statically built harness in a container (`--cpus=2 --cpuset-cpus=6,10
--memory=1g --memory-swap=1g`, `GOMAXPROCS=2`, host network), both pinned
to CT CPUs 6 and 10. Flags: `-only list -list-seed 10000000 -list-reps 20`.
Seeded 10,000,000 emails in 12m6.765s (7697 MB `emails` total, 4907 MB
indexes):

```
DETAIL phase=list seeded=10000000 in 12m6.765s
DETAIL phase=list emails_total_size=7697 MB emails_indexes_size=4907 MB
RESULT phase=list-first-page target="p95<300ms at seed=10000000" n=20 errors=0 p50=3.9ms p95=8.0ms p99=8.4ms max=8.4ms verdict=PASS
RESULT phase=list-deep-cursor target="p95<300ms at seed=10000000" n=20 errors=0 p50=4.1ms p95=4.9ms p99=5.1ms max=5.1ms verdict=PASS
RESULT phase=list-status-sent target="p95<300ms at seed=10000000" n=20 errors=0 p50=3.9ms p95=8.0ms p99=11.8ms max=11.8ms verdict=PASS
RESULT phase=list-search-q target="p95<300ms at seed=10000000" n=20 errors=0 p50=123.2ms p95=140.6ms p99=148.9ms max=148.9ms verdict=PASS
SUMMARY wall=13m40s strict=false verdicts=dashboard-list<300ms=PASS
```

The harness's fixed `PLAN name=search-q` diagnostic still runs the legacy
ordered predicate (now the dense/no-sample fallback), so its 88 s plan time
is not the endpoint measurement; the `RESULT phase=list-search-q` line is
the real HTTP handler (list + status facets) with the sampled window
prefilter. The 10M `q` subpath now passes with 159 ms of headroom.

**Constrained 3-rep full suite (2026-12-25).** Same CT 903 shape (Postgres
`--cpus=2 --cpuset-cpus=6,10 --memory=3g --memory-swap=3g`, harness
`--cpus=2 --cpuset-cpus=6,10 --memory=1g --memory-swap=1g`,
`GOMAXPROCS=2`, host network), fresh containers and scratch database per
rep, flags `-outbox-workers 1 -list-seed 1000000 -list-reps 20`. Counted
reps started at 1-minute host loads 3.30 / 3.20 / 4.51 with no concurrent
kern CI job or browser process on the CT (earlier attempts during
concurrent kern CI jobs were discarded: send-accept p99 reached 57-268 ms
while those jobs ran). All three counted reps passed every §7.4 target:

```
# Rep 1 (wall 59s, seeded 1M in 52.239s)
RESULT phase=send-accept target="p99<50ms" n=1500 errors=0 p50=6.2ms p95=12.5ms p99=21.8ms max=97.8ms verdict=PASS
RESULT phase=inbound target="1MB p99<200ms to 202" n=200 errors=0 p50=45.3ms p95=63.4ms p99=73.8ms max=81.5ms verdict=PASS
RESULT phase=outbound target=">=100/s" queued=1525 sink=1525 workers=1 sustained=614.6/s steady=642.0/s drain=2.603s verdict=PASS
RESULT phase=webhook target="event->first-attempt p95<5s" n=200 errors=0 p50=195.7ms p95=335.8ms p99=348.6ms max=351.0ms verdict=PASS
RESULT phase=list-first-page target="p95<300ms at seed=1000000" n=20 errors=0 p50=3.5ms p95=3.9ms p99=4.3ms max=4.3ms verdict=PASS
RESULT phase=list-deep-cursor target="p95<300ms at seed=1000000" n=20 errors=0 p50=3.3ms p95=3.8ms p99=4.2ms max=4.2ms verdict=PASS
RESULT phase=list-status-sent target="p95<300ms at seed=1000000" n=20 errors=0 p50=3.3ms p95=3.9ms p99=4.8ms max=4.8ms verdict=PASS
RESULT phase=list-search-q target="p95<300ms at seed=1000000" n=20 errors=0 p50=29.9ms p95=32.6ms p99=43.5ms max=43.5ms verdict=PASS
SUMMARY wall=59s strict=false verdicts=dashboard-list<300ms=PASS inbound1MB-p99<200ms=PASS outbound>=100/s=PASS send-accept-p99<50ms=PASS webhook-p95<5s=PASS

# Rep 2 (wall 1m50s, seeded 1M in 1m41.955s)
RESULT phase=send-accept target="p99<50ms" n=1500 errors=0 p50=6.4ms p95=11.7ms p99=45.2ms max=95.1ms verdict=PASS
RESULT phase=inbound target="1MB p99<200ms to 202" n=200 errors=0 p50=45.5ms p95=64.3ms p99=82.1ms max=91.2ms verdict=PASS
RESULT phase=outbound target=">=100/s" queued=1525 sink=1525 workers=1 sustained=603.0/s steady=611.3/s drain=2.602s verdict=PASS
RESULT phase=webhook target="event->first-attempt p95<5s" n=200 errors=0 p50=1186.4ms p95=1334.5ms p99=1347.6ms max=1350.9ms verdict=PASS
RESULT phase=list-first-page target="p95<300ms at seed=1000000" n=20 errors=0 p50=5.5ms p95=6.7ms p99=6.8ms max=6.8ms verdict=PASS
RESULT phase=list-deep-cursor target="p95<300ms at seed=1000000" n=20 errors=0 p50=5.3ms p95=6.0ms p99=6.2ms max=6.2ms verdict=PASS
RESULT phase=list-status-sent target="p95<300ms at seed=1000000" n=20 errors=0 p50=5.1ms p95=5.4ms p99=5.6ms max=5.6ms verdict=PASS
RESULT phase=list-search-q target="p95<300ms at seed=1000000" n=20 errors=0 p50=24.8ms p95=27.3ms p99=28.1ms max=28.1ms verdict=PASS
SUMMARY wall=1m50s strict=false verdicts=dashboard-list<300ms=PASS inbound1MB-p99<200ms=PASS outbound>=100/s=PASS send-accept-p99<50ms=PASS webhook-p95<5s=PASS

# Rep 3 (wall 1m0s, seeded 1M in 52.18s)
RESULT phase=send-accept target="p99<50ms" n=1500 errors=0 p50=6.2ms p95=11.3ms p99=26.5ms max=109.2ms verdict=PASS
RESULT phase=inbound target="1MB p99<200ms to 202" n=200 errors=0 p50=46.2ms p95=65.5ms p99=83.6ms max=89.4ms verdict=PASS
RESULT phase=outbound target=">=100/s" queued=1525 sink=1525 workers=1 sustained=629.1/s steady=648.6/s drain=2.603s verdict=PASS
RESULT phase=webhook target="event->first-attempt p95<5s" n=200 errors=0 p50=1205.5ms p95=1358.0ms p99=1373.4ms max=1377.1ms verdict=PASS
RESULT phase=list-first-page target="p95<300ms at seed=1000000" n=20 errors=0 p50=3.5ms p95=4.0ms p99=4.1ms max=4.1ms verdict=PASS
RESULT phase=list-deep-cursor target="p95<300ms at seed=1000000" n=20 errors=0 p50=3.3ms p95=3.6ms p99=4.2ms max=4.2ms verdict=PASS
RESULT phase=list-status-sent target="p95<300ms at seed=1000000" n=20 errors=0 p50=3.3ms p95=3.6ms p99=4.6ms max=4.6ms verdict=PASS
RESULT phase=list-search-q target="p95<300ms at seed=1000000" n=20 errors=0 p50=25.2ms p95=27.2ms p99=27.4ms max=27.4ms verdict=PASS
SUMMARY wall=1m0s strict=false verdicts=dashboard-list<300ms=PASS inbound1MB-p99<200ms=PASS outbound>=100/s=PASS send-accept-p99<50ms=PASS webhook-p95<5s=PASS
```

Together with the 10M list run above, all five §7.4 targets are met on
the constrained Proxmox CT reference shape; the ROADMAP §7.4 item is
ticked on this evidence.

## Limitations

- **Bigger machine than the target spec** for the original runs:
  16 cores / 13.5 GiB here vs 2 vCPU / 4 GB in §7.4, Postgres and
  sinks sharing the host, no cgroup limits applied. The
  [constrained re-run](#constrained-re-run-2-vcpu--4-gb-approximation-2026-12-13)
  above covers the reference-sized budget (with its own SMT/disk
  approximations, stated there); the linear-scan findings in the
  original runs only get worse at scale.
- **Phases are isolated**, not one mixed workload: send-accept runs
  with workers stopped (that is what "provider time excluded"
  means), inbound runs before the drain, webhook fires its own
  burst after the drain. [docs/broadcast-load-proof.md](broadcast-load-proof.md)
  covers the mixed send-while-draining case for transactional mail.
- **Rate limits disabled in the harness** (`Deps` zero = off). A
  production instance's default per-key limit throttles sustained
  `POST /v1/emails` well below the accept rate measured here; that
  is operator configuration, not accept-path cost.
- Loopback sinks only: no network latency, TLS, provider throttling,
  or real endpoint slowness. DKIM signing *is* paid (seeded verified
  domain), suppression *is* checked per send; no suppressions or
  failures are seeded, so those paths' costs are inside the numbers
  only as empty-result queries.
- List seed rows are uniform (`sent`-heavy, one recipient, short
  bodies); real bodies are larger, which inflates both. Sends in
  the accept phase are small single-recipient messages.
- Shared-host noise: this machine runs other containers; treat
  single-run tails (notably the first smoke's cold p99 spike before
  warmup existed) as weather, and re-run before acting on small
  deltas.
