<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/logo-dark.svg">
  <img alt="herald" src="assets/logo.svg" width="380">
</picture>

**The town crier for your application's mail.**

[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)
[![PRs welcome](https://img.shields.io/badge/PRs-welcome-brightgreen.svg)](CONTRIBUTING.md)
[![status: pre-alpha](https://img.shields.io/badge/status-pre--alpha-orange.svg)](ROADMAP.md)

Herald is an open-source, self-hosted email platform: a send/receive API,
delivery events, and suppression management — the boring 90% of email
infrastructure, done properly.

## What it does

- **Send** transactional and bulk email through SES or any SMTP relay
- **Receive** inbound mail as raw RFC822 via authenticated push — no port 25 required
- **Track** the delivery lifecycle: sent → delivered → bounced/complained
- **Notify** your app with signed webhooks on every event

## What it deliberately isn't

- Not an MTA — delivery stays on providers that already solved deliverability
- Not a workflow/automation builder, not an IMAP mailbox, not a SaaS billing
  control plane — see [ROADMAP.md](ROADMAP.md) non-goals

## Status

Pre-alpha. The API contract is defined first; implementation follows
[ROADMAP.md](ROADMAP.md). First consumer is Invico — herald is dogfooded in
production before it ships.

## Docs

- [Architecture](docs/architecture.md) — system design, clean-room policy, data model
- [API surface](docs/api.md) — v0.1 endpoints and payload shapes
- [Development setup](docs/development.md) — stack, layout, testing philosophy
- [Roadmap](ROADMAP.md) — what ships when, and what never ships
- [Agent kickoff prompt](PROMPT.md) — self-contained brief for building v0.1

## Contributing

Contributions are welcome — read [CONTRIBUTING.md](CONTRIBUTING.md) first.
Two things matter most: small diffs, and the **clean-room license policy**
(no code from AGPL or clause-restricted projects; implementations must be
original). Bugs and features go through the issue templates, questions and
ideas through [Discussions](https://github.com/Dvorinka/herald/discussions).

Security issues: see [SECURITY.md](SECURITY.md) — never a public issue.

## License

MIT — see [LICENSE](LICENSE).
