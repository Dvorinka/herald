# Herald Autonomous Program Handoff

Owner: antigravity (gemini-pro-orchestrator-neon)
Updated at: 2027-01-01T23:30:00Z
Canonical artifact: HANDOFF.md
Goal: Execute the v1.17-v1.19 Enterprise, Post-Quantum Security, Settings Sovereignty, Scale, Unified Conversations, OAuth 2.1 MCP, Dashboard 2 UX, Connectors, and One-Click Deployment program across Slices 0-9.
Approved scope:
- Local feature branch `feat/v1-17-enterprise-overhaul` branched from `origin/main` (`v1.16.1`, `d2adb0ee`).
- Additive-only `/v1` API evolution, Go 1.27.5 stdlib-only post-quantum cryptography (`crypto/mlkem`, `crypto/mldsa`, `crypto/hpke`, `crypto/tls`, `crypto/hkdf`), clean-room permissive deps only.
- NEVER re-introduce paid AWS CloudWatch/SNS/SES monitoring calls or polling (removed in PR #449).
- Do NOT push to remote, open PRs, merge, or mutate live production infrastructure without explicit user approval.
Completed:
- Slice 0 (`feb3727c`): Synced `feat/v1-17-enterprise-overhaul` from `origin/main` (`d2adb0ee`, `v1.16.1`), verified baseline Go and web checks, reconciled `ROADMAP.md` (`v1.11.0`-`v1.16.1` shipped summaries + `v1.17`-`v1.19` tracks + honest H1/H2 notes), created `HANDOFF.md`.
- Slice 1 (`49f14b2d`): Added `internal/pqc/` (`tls.go`, `hpke.go`, `mldsa.go`, `pqc_test.go`), RFC 5869 HKDF `v2:` scoped sealing with `v1:`/legacy fallback in `internal/secret/secret.go`, wired PQ TLS (`HERALD_TLS_PQ_MODE=hybrid|strict|classic`) across `internal/netguard/guard.go`, `internal/provider/{smtp,direct}.go`, `internal/imap/client.go`, `cmd/herald/{mx_tls,main,doctor_mx,config}.go`, added `herald secrets pq-keygen`, `herald backup seal|open`, `herald doctor pq`, Prometheus `herald_tls_handshakes_total`, and `SecurityControls` PQ fields in OpenAPI + `internal/api/posture.go`.
- Slice 2 (`de375d8b`): Complete v1.17 enterprise/PQ hardening. Migration `20270102000000_enterprise_security_pqc.sql` + `projects.siem_webhook_url_encrypted` in `sealedColumnsToRotate`; ML-DSA-65 dual-signed webhooks + `/.well-known/herald-webhook-keys.json` + `/v1/webhook-endpoints/public-keys` + Go/TS/Python SDK verifiers (cross-language Go->Node 26 vector verified); ML-DSA-65 audit checkpoints + `herald audit verify-checkpoint`; opt-in `hbenc1:` body encryption at rest (inbound bytea & S3 before SHA-256, outbound `emails.go` & `emails_fast.go`, legacy fallback); `GET/PATCH /v1/settings/security`, `require_totp` enforcement, `internal/auditforwarder/` SIEM worker (`backgroundLoops=14`), `sessionRateLimit` wired via `Deps`; posture UI + `messages-cs.ts` + `docs/threat-model.md`.
- Slice 3 (`b6346224`): Settings Sovereignty (`S11.1`-`S11.4`; `S11.5` partial until Slices 8-9 Compose/Helm/Fly/Railway docs + E2E). Migration `20270102010000_instance_settings.sql` (`coreTables` + `sealedColumnsToRotate`), `internal/settings/` registry/resolver/atomic `HERALD_ENV_FILE` writeback (100% parity with `cmd/herald/config.go`), `internal/store/instance_settings.go`, `/v1/settings/{schema,instance,instance/:key,instance/sync}`, startup override boot loader + hot reload (`tls_pq_mode`, `encrypt_bodies_at_rest`), `cmd/herald/settings_cli.go` (secrets via `--stdin` only), MCP `settings` actions + `herald://settings/schema`, Settings **Instance** & **Security** tabs + mock + Czech strings + `docs/settings-contract.md` + `docs/deploy.md`.
- Slice 4 (`44401f38`): Scale, materialized `conversations` (`H2`+`H3`), rollup-backed `90d` stats, latency percentiles, mailbox-provider breakdown, `GET /v1/stats/export`, `mode=live|test` on stats/events/voice, `GET /v1/dashboard/bootstrap`, and shared SSE-first cache sync (`H12`). Migration `20270102020000_conversations_materialized.sql` (`coreTables` updated, `AFTER INSERT` triggers, backfill).
- Slice 5 (`66665981`): MCP OAuth 2.1 + PKCE (S256) + RFC 7591 DCR + RFC 9728/8414 metadata + `/oauth/consent` UI + Connect active grants revocation (`H9`), plus agent-grade CLI (`--output json|jsonl|table|yaml`, `--fields`, `--quiet`, `--all`/`--max-pages`, `schema`, `status`, `setup`, `webhooks listen --forward`). Migration `20270102030000_mcp_oauth.sql` (`oauth_clients`, `oauth_auth_codes`, `oauth_tokens` added to `coreTables`).
- Slice 6 (`3e2ff0b0`): Dashboard 2 core shell (`H1`, `H4`, `H5`, `H6`, `H7`, `H10`, `H14`, `H15`): `ui_prefs` migration `20270102040000_user_ui_preferences.sql` + API allowlist/32 KiB validation, honest Test mode guards (`TestModeEmpty` + `mode` in analytics/events/voice), Overview bootstrap + calm horizontal ops bar + Customize popover + SSE-aware polling suppression, sidebar pin/hide + mobile bottom tab bar, real compact density tokens + Appearance tab, own `Checkbox`/`NumberField`/`Disclosure` replacing all 19 raw native control files + `no-native-controls.test.ts`, `routes-audit.test.ts`, expanded `i18n.test.ts` (`tText`, nav/role labels) + Czech parity.
- Slice 7: Smart one-field connections (`H8`), Conversations UI (`H3`), Analytics/Emails/title polish (`v1.18` complete). Added `POST /v1/domains/:id/dns-sync/cloudflare` (`netguard`-guarded one-shot token), `GET /v1/inbound-sources/oauth/{start,callback}` (session-cookie PKCE S256 + sealed user-bound state), `copy_credentials_from_sender_id` on SMS & voice sender create, clean-room QR generator (`web/src/lib/qr.ts` + test), `smart-connect.tsx` (API key/SMTP URI auto-detect, CF sync dialog, Firebase JSON/`.p8` dropzone, Android QR pairing), elevated `sms-conversations.tsx` (contact names, unread badges, mark-read, Load older, template picker), `analytics.tsx` (`90d`, latency card, mailbox breakdown, CSV/JSON export), `emails.tsx` saved filters (`ui_prefs`), `<title>Herald</title>`, and Czech parity.
Current state:
- Slices 0-7 complete and verified (`v1.17` and `v1.18` complete); committing Slice 7 and moving directly to Slice 8 (AWS SNS two-way SMS, webhook payload formatters + sealed custom headers, SDK/n8n/Terraform expansion, one-click deploy manifests, and `S11.5` docs).
Next action:
- Ordered queue:
  1. Slice 2: ML-DSA-65 dual-signed webhooks + `.well-known/herald-webhook-keys.json` + SDK verifiers; PQ audit checkpoints; opt-in `hbenc1:` body encryption at rest; `GET/PATCH /v1/settings/security` (`require_totp`, `encrypt_bodies_at_rest`, SIEM webhook forwarder); clean `sessionRateLimit` wiring.
  3. Slice 3: Settings Sovereignty (`S11.1`-`S11.5`: `internal/settings/`, `instance_settings` migration, atomic `HERALD_ENV_FILE` writeback, API/UI/CLI/MCP parity).
  4. Slice 4: Materialized `conversations` table (`H2`+`H3`), phone digit normalization, rollup-backed `EmailStats` (`7d`/`30d`/`90d`), latency percentiles, mailbox-provider breakdown, `GET /v1/stats/export`, `GET /v1/dashboard/bootstrap`, SSE-first React Query cache sync (`H12`).
  5. Slice 5: MCP OAuth 2.1 + PKCE + DCR (`H9`) + consent UI + agent-grade CLI (`--output`, `--fields`, `--quiet`, `--all`, `schema`, `status`, `setup`, `webhooks listen`).
  6. Slice 6: Dashboard 2 core shell (`H1`, `H4`, `H5`, `H6`, `H7`, `H10`, `H14`, `H15`): `ui_prefs` migration, honest Test mode, Overview bootstrap/customize, real density tokens + Appearance tab, zero raw native controls + static guard, route & Czech i18n audits.
  7. Slice 7: Smart one-field connections (`H8`), QR pairing, unified vendor creds, OAuth mailbox consent, Conversations UI elevation (`H3`), Analytics/Emails/Inbound `status_counts`/H11/H13/H16 polish.
  8. Slice 8: AWS SNS two-way inbound SMS, webhook payload formatters (Slack/Discord/Teams/PagerDuty) + custom headers, n8n/Terraform/SDK expansion, one-click deploy manifests (`docker-compose.prod.yml`, Caddy, Nginx, Render, Railway, Coolify, Dokploy, DO, Helm, upgraded `install-app.sh`).
  9. Slice 9: Full sequential verification (`just lint`, `go build ./...`, `go test ./... -race -count=1 -timeout 25m`, `just coverage`, SDK/integration tests, `just web-check`, live embedded binary smoke + visual QA at 1440px and 390px light/dark, `just docs-build`), `.gitkeep` restore, `CHANGELOG.md` update, final clean commit.
Measured evidence:
- Baseline Go (`GOTMPDIR=$PWD/.cache/go-tmp just lint && go test ./internal/secret/... ./internal/netguard/... ./internal/surface/... ./internal/store/... -count=1`): exit 0 (`go vet` clean; `internal/secret` 0.005s, `internal/netguard` 0.009s, `internal/surface` 0.266s, `internal/store` 71.800s).
- Baseline web (`cd web && ./node_modules/.bin/oxlint --threads=1 && ./node_modules/.bin/tsc -b && ./node_modules/.bin/vitest run`): exit 0 (oxlint 0 warnings/0 errors across 280 files, `tsc -b` clean, Vitest 39 files / 311 tests passed in 4.71s).
- Go 1.27.5 stdlib verified via `go doc`: `crypto/hkdf`, `crypto/hpke` (`MLKEM768X25519`, `NewSender`, `NewRecipient`), `crypto/mldsa` (`MLDSA65`, `SignDeterministic`, `Verify`), `crypto/tls` (`X25519MLKEM768`, `SecP256r1MLKEM768`, `SecP384r1MLKEM1024`, `MLKEM1024`).
Inferred or unverified claims:
- Full `go test ./... -race`, Playwright E2E, SDK suites, and `just docs-build` have not run yet at baseline (scheduled for Slice 9 and targeted per-slice runs).
Open risks:
- 13-16 GB RAM workstation: run heavy Go/Vite/Playwright commands sequentially, never concurrently; always set `GOTMPDIR=$PWD/.cache/go-tmp`.
- Direct `web/node_modules/.bin/*` invocation is faster/more reliable than `pnpm` wrapper in this shell (use `pnpm` only where script hooks are needed).
- `web/dist/.gitkeep` and `docs-site/dist/.gitkeep` must be restored after every build.
Exact verification commands:
- `GOTMPDIR=$PWD/.cache/go-tmp just lint`
- `GOTMPDIR=$PWD/.cache/go-tmp go test ./internal/secret/... ./internal/netguard/... ./internal/surface/... ./internal/store/... -count=1`
- `cd web && ./node_modules/.bin/oxlint --threads=1 && ./node_modules/.bin/tsc -b && ./node_modules/.bin/vitest run`
- `just web-generate && just sdk-generate && just coverage`
- `just docs-build`
Branch / worktree / PR:
- Branch: `feat/v1-17-enterprise-overhaul` (base: `origin/main` `d2adb0ee`, tag `v1.16.1`), main checkout `/home/tdvorak/Desktop/PROG+HTML/herald`, no PR open.
Environment / deploy / migration state:
- Local Postgres running (`herald-invico-integration-db-1` on `127.0.0.1:5432`, matching `.env`). Latest migration on `main`: `20261230170001_alert_min_sample_size.sql`. No production deploys touched.
Files or lanes owned by other agents:
- None in this checkout. (Sibling worktrees exist under `~/.t3/worktrees/herald/`; untouched.)
Blocked on user:
- None.
