# Broadcast load proof (v0.3 exit criterion)

> **Status:** executable proof, run locally. This proves the v0.3 exit
> criterion — *“A 50k-contact broadcast completes without blocking
> transactional sends”* ([ROADMAP.md](../ROADMAP.md)) — on one machine
> against a local Postgres and a loopback SMTP sink. It is not a
> production throughput certification (see [Limitations](#limitations)).

## Run it

Needs a Postgres whose role may `CREATE DATABASE` (the dev Compose
database qualifies). The harness creates its own scratch database
(`herald_load_<random>`), migrates it, and drops it afterwards
(`-keep-db` keeps it). `HERALD_DATABASE_URL` is read from the
environment and never printed.

```bash
just db                                            # Postgres in Docker, once
just broadcast-load                                # the 50k proof (minutes)
# equivalent, longhand:
set -a; . ./.env; set +a
go run ./scripts/broadcast-load -outbox-workers 4
```

Smaller smoke of the same harness (seconds to a minute):

```bash
go run ./scripts/broadcast-load -contacts 2000 -transactional 10
```

Flags: `-contacts` (default 50000), `-transactional` (default 50),
`-outbox-workers` (default 1, see below), `-timeout` (default 20m),
`-max-tx-p95` (default 5s), `-keep-db`.

This is deliberately **not** part of `just check` / CI: a full run takes
minutes and needs a disposable Postgres.

## What it proves

`scripts/broadcast-load` runs the production paths unchanged — the
`broadcast` fan-out worker and the `outbox` drain worker — against a
scratch database:

1. Seeds one project with `-contacts` contacts (bulk insert, each with a
   `name` property) in one segment, plus a verified sending domain with
   a real DKIM key (so every send pays production signing cost).
2. Creates a template broadcast to that segment and starts it.
3. Once at least a tenth of the audience is queued, sends
   `-transactional` transactional emails through `store.CreateEmail`
   (the shared create path behind `POST /v1/emails`) and measures each
   one's queue-to-sent latency from database timestamps
   (`sent_at - created_at`).
4. The provider is the real `smtp` adapter pointed at an in-process
   counting SMTP sink on `127.0.0.1`. No real mail leaves the machine.

It exits non-zero unless all of these hold: the broadcast reaches
`completed` with `recipient_count == contacts`, zero suppressed and
zero failed ledger rows (none are seeded and every contact renders);
every broadcast email reaches `sent`; the sink accepted exactly
`contacts + transactional` messages; and transactional queue-to-sent
**p95 is below 5s**.

### Why 5s?

Before the fix below, transactional sends queued behind the broadcast
in the strictly-FIFO outbox claim: at just 2,000 contacts with a
200-send backlog, p95 was **21.4s** (and it grows with backlog size —
minutes at 50k). A 5s p95 bound catches that failure mode by orders of
magnitude while leaving two orders of magnitude of headroom over the
measured post-fix latency (36ms at 10k contacts, below) for slower or
shared machines. It is loosely aligned with the §7.4 target that
asynchronous first attempts land within seconds, not with the
accept-path `POST /v1/emails` budget.

### `-outbox-workers`

Production `serve` runs one outbox loop per process; claiming is
`FOR UPDATE SKIP LOCKED`, so extra loops (or extra replicas) are safe
by design. A single loop's throughput on this machine is bound by
per-send commit latency (each send commits several transactions;
durability is not negotiable), measured at ~30 sends/s over loopback at
2,000 contacts — i.e. the 50k drain alone is a ~30-minute run.
`-outbox-workers 4` parallelises the claim/send/commit pipeline across
goroutines in the same process, which is how the measured 50k run
below was executed. The transactional-latency assertion does not
depend on worker count: with one worker at 2,000 contacts, p95 was
1.0s post-fix.

## The fix this proof required

The broadcast fan-out itself was sound (see measured rates below), but
the outbox claim (`store.ClaimEmail`) was strictly FIFO by
`next_attempt_at`: broadcast sends queued first were claimed first, so
transactional mail inserted during a drain waited behind the entire
backlog — exactly the blocking the exit criterion forbids. Two small
changes fix it (`migrations/20261212211044_outbox_broadcast_priority.sql`,
`ClaimEmail`):

- claim order leads with *is-not-a-broadcast-send* (the fan-out-only
  `broadcast` tag), FIFO within each class; broadcast rows still drain
  in order whenever no transactional work is due;
- a partial index on `(tags ? 'broadcast', next_attempt_at, created_at)`
  over claimable live rows matches that order, so claiming is an index
  walk to the first due row instead of a scan+sort of every live email
  row (which degrades quadratically over a 50k drain).

Covered by `TestClaimEmailPrefersTransactionalOverBroadcast`.

## Measured results (local machine)

Full 50k run on this machine (2026-12-12, Docker Postgres on localhost,
loopback SMTP sink, DKIM signing on every send, `-outbox-workers 4`):

```
$ go run ./scripts/broadcast-load -contacts 50000 -transactional 50 -timeout 30m -outbox-workers 4
seeded 50000 contacts in 1.965s
injected 50 transactional sends in 929ms with 5000 broadcast sends already queued
broadcast completed after 1m26s of fan-out (recipients=50000 suppressed=0 failed=0)
PASS contacts=50000 transactional=50 workers=4
  seed: 1.965s | fan-out to completed: 1m26s (581 queued/s)
  full drain (fan-out+drain to all sent): 10m54s (77 sent/s incl. sink)
  transactional queue-to-sent: n=50 p50=62ms p95=124ms max=132ms (bound p95 < 5s)
  backlog at injection: 5000 broadcast sends queued; sink accepted 50050
  wall time: 11m0s
```

The transactional sends were injected while fan-out was still queueing
(5,000 queued, ~45,000 not yet fanned out) and all 50 were `sent`
within 132ms while the remaining ~50k broadcast sends drained behind
them. The drain rate declines over the run (early ~120/s, late ~70/s)
as the emails/broadcast_sends tables and their indexes grow; the
fan-out rate is steadier (~581/s average over 500 batches).

Earlier runs on the same machine, same harness (Docker Postgres on
localhost, loopback sink, DKIM signing on every send):

| Run | Contacts | Workers | Fan-out to `completed` | Tx p95 queue→sent |
|---|---|---|---|---|
| pre-fix, 2,000 contacts | 2,000 | 1 | ~3s (~770 queued/s) | **21.4s — FAIL** |
| post-fix, 2,000 contacts | 2,000 | 1 | ~3s | 1.0s |
| post-fix, 2,000 contacts | 2,000 | 4 | ~3s | 2.4s |
| post-fix, 10,000 contacts | 10,000 | 4 | 15s (~674 queued/s) | 36ms |

## Limitations

- **Local numbers only.** Docker Postgres and the SMTP sink share this
  host with the workers; loopback has no network latency, TLS, or
  provider rate limits, and the sink discards bodies after counting.
  A production provider (per-connection TLS setup, provider-side
  throttling) will drain slower.
- One project, one segment, no suppressions or render failures seeded:
  the counts reconcile exactly because nothing fails by design. The
  suppressed/failed ledger paths are covered by the broadcast API
  tests, not by this proof.
- Four outbox workers (above) vs. one loop per `serve` process.
- Fan-out batch size is fixed at 100 in `store.FanOutBroadcastOnce`;
  at 50k contacts the audience re-scan (`NOT EXISTS` over already-sent
  contacts per batch) is the fan-out's main cost and is included in
  the measured fan-out time.
