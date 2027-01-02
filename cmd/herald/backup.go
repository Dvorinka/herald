package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Dvorinka/herald/internal/blobstore"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/migrations"
)

// backupDefaultSample bounds how many stored bodies `herald backup verify`
// probes per table. It is a spot check, not a full audit: a full pass over
// every object would download (or HEAD) the whole bucket on every run.
const backupDefaultSample = 20

// coreTables is every table the embedded migrations create, in migration
// order. TestBackupCoreTablesMatchMigrations parses migrations/*.sql and
// fails if this list drifts, so adding a table means adding it here too.
// A restored database at migration head must have all of them.
var coreTables = []string{
	"projects", "api_keys", "events",
	"emails", "email_recipients", "idempotency_keys",
	"inbound_messages",
	"suppressions",
	"webhook_endpoints", "webhook_deliveries",
	"domains",
	"webhook_endpoint_previous_secrets",
	"users", "sessions", "project_memberships",
	"templates", "template_versions",
	"rate_limit_buckets",
	"email_attachments",
	"providers",
	"inbound_sources",
	"user_recovery_codes",
	"project_invites",
	"user_preferences",
	"topics", "subscriptions", "segments",
	"contacts",
	"broadcasts", "broadcast_sends",
	"triggers",
	"inbound_addresses",
	"dmarc_reports",
	"alert_states",
	"inbound_routes",
	"tlsrpt_reports",
	"domain_health_checks",
	"event_daily_rollups",
	"organizations", "organization_memberships",
	"sms_senders", "sms_messages", "sms_inbound_messages",
	"sms_templates", "sms_template_versions", "sms_broadcasts", "sms_broadcast_recipients",
	"push_subscriptions", "push_messages", "push_senders",
	"user_oidc_identities", "audit_records",
	"direct_warmup_schedules", "direct_warmup_usage",
	"verifications",
	"voice_senders", "voice_calls", "voice_inbound_calls",
	"cost_entries",
	"contact_consents", "tracking_links", "deliverability_reports",
	"sender_identities",
	"instance_settings",
	"conversations",
	"oauth_clients", "oauth_auth_codes", "oauth_tokens",
}

// backupCheck is one named PASS/FAIL line of a verify report.
type backupCheck struct {
	Name   string `json:"name"`
	Status string `json:"status"` // "pass" | "fail"
	Detail string `json:"detail,omitempty"`
}

// backupReport is the full result of `herald backup verify`.
type backupReport struct {
	OK     bool          `json:"ok"`
	Checks []backupCheck `json:"checks"`
}

func (r backupReport) failed() int {
	n := 0
	for _, c := range r.Checks {
		if c.Status == "fail" {
			n++
		}
	}
	return n
}

// byteaStats summarises bytea-mode bodies: how many rows hold bytes at all,
// and how many of the sampled rows are empty.
type byteaStats struct {
	InboundCount    int64
	AttachmentCount int64
	InboundEmpty    int
	AttachmentEmpty int
}

// backupDB is the database surface verify needs. It is an interface so the
// verify logic is testable without Postgres; pgBackupDB is the real one.
type backupDB interface {
	Ping(ctx context.Context) error
	PendingMigrations(ctx context.Context) (bool, error)
	ExistingTables(ctx context.Context) (map[string]bool, error)
	// ObjectPointers returns up to sample object keys per table, newest
	// first, for rows whose body lives in object storage.
	ObjectPointers(ctx context.Context, sample int) (inbound, attachments []string, err error)
	// ByteaStats counts bytea-mode rows and samples their lengths.
	ByteaStats(ctx context.Context, sample int) (byteaStats, error)
	// VerifyAuditChain checks the hash-chained durable audit trail.
	VerifyAuditChain(ctx context.Context) (int, error)
}

type pgBackupDB struct{ pool *pgxpool.Pool }

func (d pgBackupDB) Ping(ctx context.Context) error { return d.pool.Ping(ctx) }

func (d pgBackupDB) PendingMigrations(ctx context.Context) (bool, error) {
	return migrations.Pending(ctx, d.pool)
}

func (d pgBackupDB) ExistingTables(ctx context.Context) (map[string]bool, error) {
	rows, err := d.pool.Query(ctx, `SELECT table_name FROM information_schema.tables WHERE table_schema = 'public' AND table_type = 'BASE TABLE'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out[name] = true
	}
	return out, rows.Err()
}

func (d pgBackupDB) ObjectPointers(ctx context.Context, sample int) (inbound, attachments []string, err error) {
	inbound, err = d.keys(ctx, `SELECT blob_key FROM inbound_messages WHERE blob_key IS NOT NULL ORDER BY received_at DESC, id DESC LIMIT $1`, sample)
	if err != nil {
		return nil, nil, fmt.Errorf("inbound blob keys: %w", err)
	}
	// email_attachments has no timestamp of its own; order through emails.
	attachments, err = d.keys(ctx, `SELECT a.content_key FROM email_attachments a JOIN emails e ON e.id = a.email_id
		WHERE a.content_key IS NOT NULL ORDER BY e.created_at DESC, a.email_id DESC, a.position LIMIT $1`, sample)
	if err != nil {
		return nil, nil, fmt.Errorf("attachment blob keys: %w", err)
	}
	return inbound, attachments, nil
}

func (d pgBackupDB) keys(ctx context.Context, query string, sample int) ([]string, error) {
	rows, err := d.pool.Query(ctx, query, sample)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		out = append(out, key)
	}
	return out, rows.Err()
}

func (d pgBackupDB) ByteaStats(ctx context.Context, sample int) (byteaStats, error) {
	var st byteaStats
	err := d.pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM inbound_messages WHERE raw IS NOT NULL),
		(SELECT count(*) FROM email_attachments WHERE content IS NOT NULL)`).Scan(&st.InboundCount, &st.AttachmentCount)
	if err != nil {
		return st, err
	}
	// Sample the newest rows and look for zero-length bodies. octet_length
	// reads length only, so the sample never pulls body bytes out.
	err = d.pool.QueryRow(ctx, `SELECT count(*) FROM (
		SELECT octet_length(raw) AS n FROM inbound_messages WHERE raw IS NOT NULL
		ORDER BY received_at DESC, id DESC LIMIT $1) s WHERE n = 0`, sample).Scan(&st.InboundEmpty)
	if err != nil {
		return st, err
	}
	err = d.pool.QueryRow(ctx, `SELECT count(*) FROM (
		SELECT octet_length(a.content) AS n FROM email_attachments a JOIN emails e ON e.id = a.email_id
		WHERE a.content IS NOT NULL ORDER BY e.created_at DESC, a.email_id DESC, a.position LIMIT $1) s WHERE n = 0`, sample).Scan(&st.AttachmentEmpty)
	return st, err
}

func (d pgBackupDB) VerifyAuditChain(ctx context.Context) (int, error) {
	return store.New(d.pool).VerifyAuditChain(ctx)
}

// blobHeadStore is the optional HEAD surface verify prefers over Get, so a
// sample check does not download bodies. blobstore's S3 store implements it.
type blobHeadStore interface {
	Head(ctx context.Context, key string) (int64, error)
}

// blobExists reports whether key can be read back from blobs. It prefers
// Head when the store offers it and falls back to a bounded Get.
func blobExists(ctx context.Context, blobs blobstore.Store, key string) error {
	if h, ok := blobs.(blobHeadStore); ok {
		_, err := h.Head(ctx, key)
		return err
	}
	data, err := blobs.Get(ctx, key)
	if err != nil {
		return err
	}
	if len(data) == 0 {
		return errors.New("object is empty")
	}
	return nil
}

// Probe each column covered by rotation, including retired webhook secrets.
// This is a spot check. A dry-run rotation verifies every row.
func (d pgBackupDB) checkSealedSamples(ctx context.Context, kr *secret.Keyring) (int, error) {
	checked := 0
	for _, sc := range sealedColumnsToRotate {
		var blob []byte
		err := d.pool.QueryRow(ctx, fmt.Sprintf(`SELECT %s FROM %s WHERE octet_length(%s) > 0 LIMIT 1`, sc.column, sc.table, sc.column)).Scan(&blob)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return checked, fmt.Errorf("cannot sample %s.%s: %w", sc.table, sc.column, err)
		}
		if _, err := kr.Open(blob); err != nil {
			return checked, fmt.Errorf("cannot decrypt sample from %s.%s", sc.table, sc.column)
		}
		checked++
	}
	return checked, nil
}

func verifyBackup(ctx context.Context, db backupDB, blobs blobstore.Store, secretKey string, sample int) backupReport {
	return verifyBackupWithKeyring(ctx, db, blobs, secretKey, "", sample)
}

func verifyBackupWithKeyring(ctx context.Context, db backupDB, blobs blobstore.Store, secretKey, secretKeys string, sample int) backupReport {
	if sample <= 0 {
		sample = backupDefaultSample
	}
	var checks []backupCheck
	add := func(name, status, detail string) {
		checks = append(checks, backupCheck{Name: name, Status: status, Detail: detail})
	}

	// Secret key / keyring first: independent of the database so a restored
	// host with a missing key still gets a clear verdict.
	kr, krErr := secret.ParseKeyring(secretKey, secretKeys)
	if krErr != nil {
		add("secret_key", "fail", krErr.Error())
	} else if strings.TrimSpace(secretKeys) != "" {
		add("secret_key", "pass", fmt.Sprintf("HERALD_SECRET_KEYS parses (%d keys, active=%s)", len(kr.KeyIDs()), kr.ActiveID()))
	} else {
		add("secret_key", "pass", "HERALD_SECRET_KEY is set and parses as a 32-byte base64 key")
	}

	if err := db.Ping(ctx); err != nil {
		// Everything below needs the database; fail them explicitly rather
		// than cascading connection errors (or hanging on retries).
		add("database", "fail", fmt.Sprintf("unreachable: %v", err))
		add("migrations", "fail", "skipped: database unreachable")
		add("schema", "fail", "skipped: database unreachable")
		add("storage", "fail", "skipped: database unreachable")
		add("audit_chain", "fail", "skipped: database unreachable")
		return backupReport{OK: false, Checks: checks}
	}
	add("database", "pass", "reachable")

	if prober, ok := db.(pgBackupDB); ok && kr != nil {
		if n, err := prober.checkSealedSamples(ctx, kr); err != nil {
			add("secret_decrypt", "fail", err.Error())
		} else if n > 0 {
			add("secret_decrypt", "pass", fmt.Sprintf("decrypted samples from %d columns", n))
		}
	}

	if pending, err := db.PendingMigrations(ctx); err != nil {
		add("migrations", "fail", fmt.Sprintf("checking migrations: %v", err))
	} else if pending {
		add("migrations", "fail", "pending migrations; run `herald migrate up`")
	} else {
		add("migrations", "pass", "at migration head")
	}

	if existing, err := db.ExistingTables(ctx); err != nil {
		add("schema", "fail", fmt.Sprintf("listing tables: %v", err))
	} else {
		var missing []string
		for _, name := range coreTables {
			if !existing[name] {
				missing = append(missing, name)
			}
		}
		if len(missing) > 0 {
			add("schema", "fail", fmt.Sprintf("missing core tables: %s", strings.Join(missing, ", ")))
		} else {
			add("schema", "pass", fmt.Sprintf("all %d core tables present", len(coreTables)))
		}
	}

	if blobs != nil {
		inboundKeys, attachmentKeys, err := db.ObjectPointers(ctx, sample)
		if err != nil {
			add("storage", "fail", fmt.Sprintf("listing referenced objects: %v", err))
		} else {
			var missing []string
			checked := 0
			for _, key := range append(append([]string{}, inboundKeys...), attachmentKeys...) {
				checked++
				if err := blobExists(ctx, blobs, key); err != nil {
					missing = append(missing, key)
				}
			}
			if len(missing) > 0 {
				add("storage", "fail", fmt.Sprintf("object storage: %d of %d sampled referenced objects missing or unreadable (first: %s)",
					len(missing), checked, strings.Join(firstN(missing, 5), ", ")))
			} else {
				add("storage", "pass", fmt.Sprintf("object storage: sampled %d referenced objects (%d inbound, %d attachments, newest first), all present",
					checked, len(inboundKeys), len(attachmentKeys)))
			}
		}
	} else {
		st, err := db.ByteaStats(ctx, sample)
		if err != nil {
			add("storage", "fail", fmt.Sprintf("checking bytea bodies: %v", err))
		} else if st.InboundEmpty > 0 || st.AttachmentEmpty > 0 {
			add("storage", "fail", fmt.Sprintf("postgres bytea mode: %d sampled inbound raw rows and %d sampled attachment rows are empty (%d inbound rows, %d attachment rows hold bytes)",
				st.InboundEmpty, st.AttachmentEmpty, st.InboundCount, st.AttachmentCount))
		} else {
			add("storage", "pass", fmt.Sprintf("postgres bytea mode: %d inbound raw rows and %d attachment rows hold bytes; sampled rows are non-empty",
				st.InboundCount, st.AttachmentCount))
		}
	}

	if checked, err := db.VerifyAuditChain(ctx); err != nil {
		add("audit_chain", "fail", fmt.Sprintf("audit chain verification failed after %d records: %v", checked, err))
	} else {
		add("audit_chain", "pass", fmt.Sprintf("hash chain intact (%d records verified)", checked))
	}

	rep := backupReport{Checks: checks}
	rep.OK = rep.failed() == 0
	return rep
}

func firstN(items []string, n int) []string {
	if len(items) > n {
		return items[:n]
	}
	return items
}

// parseBackupVerifyArgs parses `herald backup verify` flags: --json and
// --sample N (or --sample=N). Everything else is a usage error.
func parseBackupVerifyArgs(args []string) (jsonOut bool, sample int, err error) {
	sample = backupDefaultSample
	for i := 0; i < len(args); i++ {
		a := args[i]
		name, val, hasVal := strings.TrimPrefix(a, "--"), "", false
		if !strings.HasPrefix(a, "--") {
			return false, 0, fmt.Errorf("unknown backup verify argument %q\n%s", a, usage)
		}
		if n, v, found := strings.Cut(name, "="); found {
			name, val, hasVal = n, v, true
		}
		switch name {
		case "json":
			if hasVal {
				return false, 0, fmt.Errorf("--json takes no value\n%s", usage)
			}
			jsonOut = true
		case "sample":
			if !hasVal {
				if i+1 >= len(args) {
					return false, 0, fmt.Errorf("--sample needs a value\n%s", usage)
				}
				i++
				val = args[i]
			}
			n, convErr := strconv.Atoi(val)
			if convErr != nil || n < 1 || n > 1000 {
				return false, 0, fmt.Errorf("--sample %q is not a count between 1 and 1000\n%s", val, usage)
			}
			sample = n
		default:
			return false, 0, fmt.Errorf("unknown backup verify argument %q\n%s", a, usage)
		}
	}
	return jsonOut, sample, nil
}

// printBackupReport writes the report as human lines or, with asJSON, one
// JSON object on stdout.
func printBackupReport(stdout io.Writer, rep backupReport, asJSON bool) error {
	if asJSON {
		raw, err := json.MarshalIndent(rep, "", "  ")
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(stdout, string(raw))
		return err
	}
	if _, err := fmt.Fprintln(stdout, "herald backup verify"); err != nil {
		return err
	}
	for _, c := range rep.Checks {
		status := "PASS"
		if c.Status != "pass" {
			status = "FAIL"
		}
		if _, err := fmt.Fprintf(stdout, "%s %s: %s\n", status, c.Name, c.Detail); err != nil {
			return err
		}
	}
	if rep.OK {
		_, err := fmt.Fprintln(stdout, "verdict: PASS")
		return err
	}
	_, err := fmt.Fprintf(stdout, "verdict: FAIL (%d of %d checks failed)\n", rep.failed(), len(rep.Checks))
	return err
}

// backupCLI runs `herald backup verify`: a read-only check that a restored
// (or live) instance has its database at migration head, its core tables,
// its secret key and a sample of its stored bodies. Any FAIL exits nonzero.
func backupCLI(ctx context.Context, cfg config, args []string, pool *pgxpool.Pool, stdout io.Writer) error {
	if len(args) == 0 || args[0] != "verify" {
		if len(args) > 0 {
			return fmt.Errorf("unknown backup command %q\n%s", args[0], usage)
		}
		return fmt.Errorf("usage: herald backup verify [--json] [--sample N]\n%s", usage)
	}
	asJSON, sample, err := parseBackupVerifyArgs(args[1:])
	if err != nil {
		return err
	}
	blobs, err := blobStore(cfg)
	if err != nil {
		return err
	}
	rep := verifyBackupWithKeyring(ctx, pgBackupDB{pool: pool}, blobs, cfg.secretKey, cfg.secretKeys, sample)
	if err := printBackupReport(stdout, rep, asJSON); err != nil {
		return err
	}
	if !rep.OK {
		return errors.New("backup verify failed")
	}
	return nil
}
