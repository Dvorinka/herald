# Contributing to herald

Thanks for considering a contribution. Herald is young, which means two
things: your input shapes it, and the bar for consistency is set right now —
these guidelines are how we keep it coherent.

## Before you start

1. Read [ROADMAP.md](ROADMAP.md) — several categories are **deliberate
   non-goals** (workflow automation, IMAP, mailbox UI, SaaS billing).
   PRs implementing non-goals will be closed regardless of quality.
2. Read [docs/architecture.md](docs/architecture.md) — positioning
   (control plane, not an MTA) and the clean-room policy are not negotiable.
3. For anything beyond a small fix, open an issue first and get a yes.
   Unsolicited large PRs are the most common way contributors waste their
   own time.

## License hygiene — read this before writing code

Herald is MIT-licensed and stays that way. That imposes one hard rule:

- **Never copy code** from AGPL-3.0 projects (Plunk, useSend), clause-restricted
  projects (Reloop — Apache-2.0 + non-compete clause), or proprietary products
  (Resend). API shapes may follow de-facto conventions; implementations must
  be original.
- Dependencies must be permissively licensed (MIT, Apache-2.0, BSD, ISC).
  If you want to add one, name it in the PR description and justify why the
  standard library doesn't cover it.
- By submitting a PR you certify you wrote the code or have the right to
  submit it under the MIT license (that's the whole DCO — we don't require
  sign-off trailers).

Violations get reverted and the contributor is asked to rewrite. This isn't
bureaucracy — it's the difference between an adoptable project and a lawsuit
magnet.

## Development setup

See [docs/development.md](docs/development.md). Short version: Go 1.2x,
PostgreSQL, `just`, Docker Compose for dev dependencies.

## Workflow

1. Fork, branch from `main`: `feat/short-name`, `fix/short-name`
2. Keep diffs small. One PR = one thing. If you find unrelated breakage,
   file an issue or a separate PR.
3. **Smallest correct change**: stdlib first, no speculative abstractions,
   no framework-itis. If you write something "for later", delete it.
4. Tests come with behavior. A PR that adds an endpoint adds the test that
   would fail without it.
5. Migrations are **append-only** once merged — never edit a shipped goose file.
6. Push, open the PR, fill the template honestly. Unchecked test-plan boxes
   mean the reviewer will ask, so just write what you actually ran.

## Commit style

Concise imperative subject, why in the body when non-obvious:

```
inbound: persist raw MIME before returning 202

A crash after parsing but before storage previously lost the message.
Storage-first ordering makes the ingest replayable.
```

No `WIP`/`fix`/`update` commits in the final history — squash-merge makes
the PR title the commit subject, so write the title like a commit message.

## Code style

- Standard Go: `go vet` clean, `gofmt`-ed, exported symbols documented
  when non-obvious
- `slog` for logging, JSON in production, no secrets in log lines ever
- Errors: wrap with context (`fmt.Errorf("persist inbound %s: %w", ...)`,
  handle at boundaries, don't panic outside `main`
- Config: env vars, validated at startup, fail fast on missing required config
- Comments explain *why*, not what — and most code shouldn't need them

## Review & merge

- Reviews are direct and technical — nothing personal, same standard for everyone
- Squash-merge is the default; keep the PR title meaningful
- Maintainers may push small fixes to your branch to unblock merge
- No response in 14 days on review feedback → PR may be closed as stale;
  reopening is always fine

## Recognition

Contributors are credited in release notes. Meaningful sustained contribution
earns triage rights — ask if you're interested after a few merged PRs.

## Questions

- Usage/deployment → [Discussions](https://github.com/Dvorinka/herald/discussions)
- Security → [SECURITY.md](SECURITY.md) (private, never a public issue)
- Everything else → open an issue with the right template
