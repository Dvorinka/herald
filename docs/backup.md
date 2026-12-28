# Backup and restore

A herald instance is three things, and backing up only one of them is the
classic way to lose mail:

1. **Postgres** — projects, keys, events, metadata, and (in the default
   `postgres` storage mode) the raw inbound MIME and attachment bytes
   themselves.
2. **The env file** — including `HERALD_SECRET_KEY` and every key in
   `HERALD_SECRET_KEYS` when configured. These decrypt stored
   webhook secrets and DKIM private keys. A database restored without the
   *same* secret key restores fine and then cannot read those values; a
   lost key cannot be regenerated back into usefulness.
3. **The object bucket** — only when `HERALD_STORAGE=s3`: Postgres then
   holds object *pointers* (`blob_key` / `content_key`), and the bytes live
   in the bucket. A database dump alone is not a backup in this mode.

`docs/deploy.md` describes the layouts below (Docker Compose, bare VM with
systemd, Fly, Railway); the dump/restore commands differ only in how you
reach Postgres.

## `herald backup verify`

After a restore — and periodically on a live instance — run the read-only
checker. It mutates nothing, prints one `PASS`/`FAIL` line per check, and
exits nonzero if anything fails:

```sh
herald backup verify             # human-readable, sample of 20 per table
herald backup verify --json      # machine-readable report for tickets/CI
herald backup verify --sample 100
```

| Check | What it proves |
|---|---|
| `secret_key` | The single key or configured keyring parses successfully |
| `secret_decrypt` | One non-empty value per populated encrypted column opens with the configured keys, including previous webhook secrets and push subscriptions |
| `database` | Postgres answers a ping on `HERALD_DATABASE_URL` |
| `migrations` | No goose migrations are pending for this binary (`herald migrate up` if it fails) |
| `schema` | Every core table the migrations create exists |
| `storage` | Bodies are readable: in `s3` mode a bounded sample (newest first, `--sample` per table) of objects referenced by `inbound_messages.blob_key` / `email_attachments.content_key` rows exists in the bucket (HEAD where the store supports it); in `postgres` mode the `bytea` rows are counted and sampled rows are non-empty |

Verify is a spot check, not a restore. See
[what verify does not cover](#what-verify-does-not-cover) below.

## Backup

### Postgres

`pg_dump` takes a consistent snapshot with no downtime and no need to stop
herald. Use the custom format (`-Fc`): it compresses, and `pg_restore` can
then restore selectively and in parallel.

Docker Compose layout (the `db` service is Postgres 16, database `herald`):

```sh
docker compose exec -T db pg_dump -U herald -d herald -Fc \
  > herald-$(date +%F-%H%M).dump
```

Bare VM / managed Postgres (source the env file so the URL never has to be
typed or logged):

```sh
set -a; . /etc/herald.env; set +a   # systemd layout from docs/deploy.md
pg_dump -Fc -f herald-$(date +%F-%H%M).dump "$HERALD_DATABASE_URL"
# or, for a local peer-authenticated install:
# sudo -u postgres pg_dump -Fc -f herald-$(date +%F-%H%M).dump herald
```

In Compose, the `db` volume *is* the database, so volume snapshots are a
valid alternative — but a `pg_dump` file is portable across Postgres
versions and hostings, which is what you want in a disaster.

### Object storage (s3 mode only)

Enable **bucket versioning** so a bad delete or sync can be rolled back,
and **replication** (same-provider cross-region, or restic/rclone to a
second provider) so the bucket survives the provider. Object keys are
deterministic and content-addressed by row, so a later bucket copy is
safe: referenced objects are never rewritten under a different key.

Take the bucket copy close to the `pg_dump`; exact simultaneity does not
matter because an object is written before its row commits — a bucket
snapshot taken after the dump may hold a few unreferenced objects (harmless;
`herald storage-gc --yes` sweeps them), never a pointer to a missing object.

```sh
# AWS S3 example; use rclone or your provider's sync for R2/MinIO.
aws s3 sync "s3://$HERALD_S3_BUCKET/$HERALD_S3_PREFIX" "backup-bucket/herald/$(date +%F)/"
```

### Secrets and encryption at rest

Back up, **encrypted and separately from the dumps**:

- the env file (`.env` in Compose, `/etc/herald.env` on systemd) —
  `HERALD_SECRET_KEY`, `HERALD_DATABASE_URL`, S3 credentials, provider
  credentials;
- any TLS certificate/key files named by `HERALD_SMTP_MX_TLS_CERT_FILE` /
  `HERALD_SUBMISSION_TLS_CERT_FILE`;
- the decryption key for the backups themselves.

Dumps contain message bodies and hashes, so treat them as sensitive as the
database: encrypt before they leave the host (for example with `age` or
`gpg`), and encrypt the bucket/volume at rest on the provider side too.
A realistic minimum retention: daily dumps for two weeks, weekly for
three months, stored off-host. Note that losing `HERALD_SECRET_KEY` (or
the backup encryption key) is total loss for the data it protects —
regenerating either key does not recover anything encrypted with the old
one.

## Restore

Order matters: database first, then migrations, then blobs, then verify.
Do not start serving writes (or run `herald storage-gc`) until verify
passes.

1. **Prepare.** Provision an empty Postgres 16 database and a volume/bucket
   as in `docs/deploy.md`. Install the env file with the *original*
   `HERALD_SECRET_KEY` and the same storage settings
   (`HERALD_STORAGE`, bucket, prefix) as the backup. Stop the old instance
   or point nothing at the new database yet.
2. **Restore the database.**

   ```sh
   # Compose: api/migrate stopped or about to be replaced; restore into db.
   docker compose stop api
   docker compose exec -T db pg_restore -U herald -d herald --clean --if-exists --no-owner \
     < herald-2026-12-12-0930.dump

   # Bare metal / managed, with the env sourced as above:
   pg_restore --clean --if-exists --no-owner -d "$HERALD_DATABASE_URL" \
     herald-2026-12-12-0930.dump
   ```

   `--clean --if-exists` makes a re-run over a partially restored database
   safe. (Restoring to a brand-new empty database is the cleanest path.)
3. **Check migrations.** Compare the dump's binary version with the one you
   will serve. If they differ, migrate before serving; if `herald backup
   verify` (next steps) reports pending migrations, that is this step
   telling you to run:

   ```sh
   herald migrate up        # Compose: docker compose run --rm migrate
   ```
4. **Restore the bucket** (s3 mode): sync the backup back so every
   `blob_key`/`content_key` resolves, before anything new is written.
5. **Verify.**

   ```sh
   herald backup verify            # add --json when filing a ticket
   ```

   Every check must PASS. A `storage` FAIL in s3 mode names missing sample
   keys; a `schema`/`migrations` FAIL means the dump and binary disagree —
   go back to steps 2–3 rather than serving.
6. **Serve and smoke-test.** Start herald, confirm `/readyz`, then send a
   test email and check one old inbound raw body reads back byte-identical
   (the dashboard's raw view or `GET /v1/inbound/{id}/raw`).

## Restore drills

A backup that has never been restored is a hope, not a backup. Recommended
cadence:

- **Monthly:** restore the latest dump into a scratch database (never the
  live one), point a scratch herald binary at it with the backed-up env,
  run `herald backup verify`, and read back one inbound raw body and one
  attachment. In s3 mode, verify against the restored bucket copy.
- **Quarterly:** one full rehearsal on a clean host/VM, timed, using only
  the off-host backup copies (dumps + env + bucket) — this is the drill
  that catches the missing secret key or the un-encrypted key nobody can
  decrypt.
- **After every upgrade** that adds migrations: confirm the pre-upgrade
  dump restores and `herald migrate up` + verify succeed against it.

Record the drill date and result somewhere you will find it during an
incident; "last successful drill" is an operational fact worth writing down.

## What verify does not cover

`herald backup verify` proves the *live* database and bucket are coherent
right now. It does not prove a backup restorable, and a PASS is not a
substitute for a restore drill:

- **Sampling.** Storage checks probe `--sample` rows per table (default
  20, newest first). An old missing object outside the sample passes
  undetected until something reads it. (Inbound raw reads verify the
  stored SHA-256 on the read path; verify itself checks existence and,
  in bytea mode, non-emptiness — not a full hash audit.)
- **Runnability of old dumps.** Nothing here restores a `pg_dump` file.
  Only `pg_restore` into a scratch database proves a dump file is intact.
- **Every stored secret.** The decryption check samples one value per
  column. Empty columns cannot prove that a key is correct. Keep older
  keys securely alongside their backups. After rotation verify a restored
  copy, including access to older credentials. Allow outstanding signed
  links and bounce addresses to expire before retiring a verification key.
- **Bucket posture.** Versioning, replication, lifecycle and
  encryption-at-rest settings are provider configuration; verify can use
  the bucket but cannot audit its settings, nor the freshness or
  off-host-ness of your copies.
- **The rest of the system.** DNS, TLS certificates, provider credentials
  and outbound delivery are outside its scope; `/readyz` and a test send
  cover those.

In short: back up all three pieces, encrypt them, and run
`herald backup verify` after every restore — then still do the drill.
