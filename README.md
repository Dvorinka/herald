# herald

**The town crier for your application's mail.**

Herald is an open-source, self-hosted email platform: a send/receive API,
delivery events, and suppression management — the boring 90% of email
infrastructure, done properly.

## What it does

- **Send** transactional and bulk email through SES or any SMTP relay
- **Receive** inbound mail as raw RFC822 via authenticated push — no port 25 required
- **Track** the delivery lifecycle: sent → delivered → bounced/complained
- **Notify** your app with signed webhooks on every event

## Status

Pre-alpha. The API contract is defined first; implementation follows
[ROADMAP.md](ROADMAP.md). First consumer is Invico — herald is dogfooded in
production before it ships.

## Docs

- [Architecture](docs/architecture.md) — system design, clean-room policy, data model
- [API surface](docs/api.md) — v0.1 endpoints and payload shapes
- [Roadmap](ROADMAP.md) — what ships when, and what never ships
- [Agent kickoff prompt](PROMPT.md) — self-contained brief for building v0.1

## License

MIT — see [LICENSE](LICENSE).
