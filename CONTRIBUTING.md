# Contributing to herald

Thanks for considering a contribution. Herald is young, which means your
input shapes it. We reply to every issue and pull request, we fix what you
report, and most feature requests that come with a real use case get built,
often by us. You don't need to write code to help: a clear issue about what
you're trying to do is a contribution.

## Before you start

1. Skim [ROADMAP.md](ROADMAP.md). If what you want is already planned, say
   so on the issue; a real user asking moves it up. The short
   [not planned yet](ROADMAP.md#not-planned-yet) list explains what herald
   isn't building and why. If you need one of those, tell us your use case
   in a Discussion; that is how things come off the list.
2. Read [docs/architecture.md](docs/architecture.md) for how the pieces fit,
   and [docs/transports.md](docs/transports.md) if you want to add a way for
   mail to get in or out. A new provider or source is the easiest
   self-contained PR in the repo.
3. For anything beyond a small fix, open an issue first and say what you plan
   to build. We answer quickly, help shape the approach, and it saves you
   rewriting a large PR. The clean-room policy below is the one rule we can't
   bend.

## License hygiene — read this before writing code

Herald is source-available under the FSL-1.1-ALv2 license (see [LICENSE](LICENSE) and [LICENSING.md](LICENSING.md)). That imposes one hard rule:

- **Never copy code** from AGPL-3.0, SSPL, BUSL, clause-restricted, MPL-2.0, or proprietary
  mail projects or provider frameworks. API shapes may follow de-facto
  conventions; implementations must be original and written clean-room.
- Dependencies must be permissively licensed (MIT, Apache-2.0, BSD, ISC).
  This applies to every module in the repository, including nested
  integrations; MPL-2.0 dependencies are not accepted. If you want to add a
  dependency, name it in the PR description and justify why the standard
  library or existing `internal/mailproto` packages don't cover it.
- By submitting a PR you certify you wrote the code or have the right to
  submit it, that your contribution is licensed under FSL-1.1-ALv2, and that
  you grant TDvorak a perpetual, worldwide, royalty-free, irrevocable license
  to relicense your contribution under the commercial license. No sign-off
  trailer is required.

Violations get reverted and the contributor is asked to rewrite. This isn't
bureaucracy — it's the difference between an adoptable project and a lawsuit
magnet.

## Development setup

See [docs/development.md](docs/development.md). Short version: Go, PostgreSQL,
`just`, Docker Compose for dev dependencies; `web/` also needs Node 24+ and pnpm.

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

- Every PR gets a reply, usually within a few days. Reviews are direct and
  technical — nothing personal, same standard for everyone
- Squash-merge is the default; keep the PR title meaningful
- Maintainers often push small fixes to your branch themselves rather than
  ask for another round
- No response in 14 days on review feedback → we may finish the PR ourselves
  (crediting you) or close it as stale; reopening is always fine

## Recognition

Contributors are credited in release notes. Meaningful sustained contribution
earns triage rights — ask if you're interested after a few merged PRs.

## Questions

- Usage/deployment → [Discussions](https://github.com/Dvorinka/herald/discussions)
- Security → [SECURITY.md](SECURITY.md) (private, never a public issue)
- Everything else → open an issue with the right template
