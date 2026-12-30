package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/blobstore"
	"github.com/Dvorinka/herald/internal/testdb"
)

func validSecretKey() string {
	return base64.StdEncoding.EncodeToString(make([]byte, 32))
}

// fakeBackupDB is the in-memory backupDB for verify-logic tests.
type fakeBackupDB struct {
	pingErr     error
	pending     bool
	pendingErr  error
	tables      map[string]bool
	inbound     []string
	attach      []string
	pointersErr error
	stats       byteaStats
	statsErr    error
	auditCount  int
	auditErr    error
}

func healthyFakeDB() *fakeBackupDB {
	tables := map[string]bool{}
	for _, name := range coreTables {
		tables[name] = true
	}
	return &fakeBackupDB{
		tables:  tables,
		inbound: []string{"inbound/prj_1/in_1"},
		attach:  []string{"attach/em_1/0"},
		stats:   byteaStats{InboundCount: 3, AttachmentCount: 2},
	}
}

func (f *fakeBackupDB) Ping(context.Context) error { return f.pingErr }
func (f *fakeBackupDB) PendingMigrations(context.Context) (bool, error) {
	return f.pending, f.pendingErr
}
func (f *fakeBackupDB) ExistingTables(context.Context) (map[string]bool, error) {
	return f.tables, nil
}
func (f *fakeBackupDB) ObjectPointers(context.Context, int) ([]string, []string, error) {
	return f.inbound, f.attach, f.pointersErr
}
func (f *fakeBackupDB) ByteaStats(context.Context, int) (byteaStats, error) {
	return f.stats, f.statsErr
}
func (f *fakeBackupDB) VerifyAuditChain(context.Context) (int, error) {
	return f.auditCount, f.auditErr
}

// fakeBlobs is a Get-only blobstore.Store: verify must fall back to Get
// when the store offers no Head.
type fakeBlobs struct{ objects map[string][]byte }

func (f *fakeBlobs) Put(_ context.Context, key string, data []byte) error {
	f.objects[key] = data
	return nil
}
func (f *fakeBlobs) Get(_ context.Context, key string) ([]byte, error) {
	data, ok := f.objects[key]
	if !ok {
		return nil, blobstore.ErrNotFound
	}
	return data, nil
}
func (f *fakeBlobs) Delete(_ context.Context, key string) error {
	delete(f.objects, key)
	return nil
}
func (f *fakeBlobs) List(_ context.Context, _ string) ([]blobstore.Object, error) {
	return nil, nil
}

func checkByName(t *testing.T, rep backupReport, name string) backupCheck {
	t.Helper()
	for _, c := range rep.Checks {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("report has no %q check: %+v", name, rep.Checks)
	return backupCheck{}
}

func TestBackupVerifyHealthy(t *testing.T) {
	ctx := context.Background()
	blobs := &fakeBlobs{objects: map[string][]byte{
		"inbound/prj_1/in_1": []byte("raw mime"),
		"attach/em_1/0":      []byte("file bytes"),
	}}
	rep := verifyBackup(ctx, healthyFakeDB(), blobs, validSecretKey(), 20)
	if !rep.OK {
		t.Fatalf("healthy fixture failed: %+v", rep.Checks)
	}
	for _, c := range rep.Checks {
		if c.Status != "pass" {
			t.Fatalf("check %s = %s (%s), want pass", c.Name, c.Status, c.Detail)
		}
	}
	if c := checkByName(t, rep, "storage"); !strings.Contains(c.Detail, "sampled 2") {
		t.Fatalf("storage detail=%q, want sampled count", c.Detail)
	}

	// Bytea mode with no object store also passes the healthy fixture.
	rep = verifyBackup(ctx, healthyFakeDB(), nil, validSecretKey(), 20)
	if !rep.OK || checkByName(t, rep, "storage").Status != "pass" {
		t.Fatalf("bytea healthy fixture failed: %+v", rep.Checks)
	}
}

func TestBackupVerifyFailures(t *testing.T) {
	ctx := context.Background()

	t.Run("pending migration", func(t *testing.T) {
		db := healthyFakeDB()
		db.pending = true
		rep := verifyBackup(ctx, db, nil, validSecretKey(), 20)
		if rep.OK || checkByName(t, rep, "migrations").Status != "fail" {
			t.Fatalf("pending migration not failed: %+v", rep.Checks)
		}
	})

	t.Run("missing table", func(t *testing.T) {
		db := healthyFakeDB()
		delete(db.tables, "inbound_messages")
		delete(db.tables, "emails")
		rep := verifyBackup(ctx, db, nil, validSecretKey(), 20)
		c := checkByName(t, rep, "schema")
		if rep.OK || c.Status != "fail" || !strings.Contains(c.Detail, "inbound_messages") || !strings.Contains(c.Detail, "emails") {
			t.Fatalf("missing table not reported: %+v", rep.Checks)
		}
	})

	t.Run("missing blob object", func(t *testing.T) {
		// Attachment key is referenced by the DB but absent from the bucket.
		blobs := &fakeBlobs{objects: map[string][]byte{"inbound/prj_1/in_1": []byte("raw")}}
		rep := verifyBackup(ctx, healthyFakeDB(), blobs, validSecretKey(), 20)
		c := checkByName(t, rep, "storage")
		if rep.OK || c.Status != "fail" || !strings.Contains(c.Detail, "attach/em_1/0") {
			t.Fatalf("missing object not reported: %+v", rep.Checks)
		}
	})

	t.Run("empty bytea sample", func(t *testing.T) {
		db := healthyFakeDB()
		db.stats.InboundEmpty = 1
		rep := verifyBackup(ctx, db, nil, validSecretKey(), 20)
		if rep.OK || checkByName(t, rep, "storage").Status != "fail" {
			t.Fatalf("empty bytea sample not failed: %+v", rep.Checks)
		}
	})

	t.Run("bad secret key is reported without printing it", func(t *testing.T) {
		const bad = "definitely-not-a-valid-key-value"
		rep := verifyBackup(ctx, healthyFakeDB(), nil, bad, 20)
		c := checkByName(t, rep, "secret_key")
		if rep.OK || c.Status != "fail" {
			t.Fatalf("bad secret key not failed: %+v", rep.Checks)
		}
		if strings.Contains(c.Detail, bad) {
			t.Fatalf("secret value leaked into detail: %q", c.Detail)
		}
	})

	t.Run("database unreachable fails every check", func(t *testing.T) {
		db := healthyFakeDB()
		db.pingErr = errors.New("connection refused")
		rep := verifyBackup(ctx, db, nil, validSecretKey(), 20)
		if rep.OK {
			t.Fatalf("unreachable database passed: %+v", rep.Checks)
		}
		for _, name := range []string{"database", "migrations", "schema", "storage", "audit_chain"} {
			if got := checkByName(t, rep, name); got.Status != "fail" {
				t.Fatalf("%s = %s, want fail (%+v)", name, got.Status, rep.Checks)
			}
		}
	})
}

func TestBackupVerifyOutputModes(t *testing.T) {
	rep := verifyBackup(context.Background(), healthyFakeDB(), nil, validSecretKey(), 20)

	var out bytes.Buffer
	if err := printBackupReport(&out, rep, true); err != nil {
		t.Fatal(err)
	}
	var decoded backupReport
	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
		t.Fatalf("json output does not parse: %v\n%s", err, out.String())
	}
	if !decoded.OK || len(decoded.Checks) != 6 {
		t.Fatalf("json report = %+v, want ok with 6 checks", decoded)
	}

	out.Reset()
	if err := printBackupReport(&out, rep, false); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"PASS secret_key:", "PASS database:", "PASS migrations:", "PASS schema:", "PASS storage:", "PASS audit_chain:", "verdict: PASS"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("human output missing %q:\n%s", want, out.String())
		}
	}
}

func TestParseBackupVerifyArgs(t *testing.T) {
	if asJSON, sample, err := parseBackupVerifyArgs(nil); err != nil || asJSON || sample != backupDefaultSample {
		t.Fatalf("defaults: json=%v sample=%d err=%v", asJSON, sample, err)
	}
	if asJSON, sample, err := parseBackupVerifyArgs([]string{"--json", "--sample=5"}); err != nil || !asJSON || sample != 5 {
		t.Fatalf("flags: json=%v sample=%d err=%v", asJSON, sample, err)
	}
	if _, sample, err := parseBackupVerifyArgs([]string{"--sample", "7"}); err != nil || sample != 7 {
		t.Fatalf("sample flag: sample=%d err=%v", sample, err)
	}
	for _, args := range [][]string{
		{"verify"}, {"--bogus"}, {"--json=true"}, {"--sample"}, {"--sample", "0"}, {"--sample", "1001"}, {"--sample", "many"},
	} {
		if _, _, err := parseBackupVerifyArgs(args); err == nil {
			t.Fatalf("args %v: want usage error", args)
		}
	}
}

// TestBackupCoreTablesMatchMigrations keeps coreTables honest: it must be
// exactly the set of tables the embedded migrations create.
func TestBackupCoreTablesMatchMigrations(t *testing.T) {
	entries, err := os.ReadDir(filepath.Join("..", "..", "migrations"))
	if err != nil {
		t.Fatal(err)
	}
	createTable := regexp.MustCompile(`CREATE TABLE (?:IF NOT EXISTS )?([a-z_]+)`)
	renamedAway := regexp.MustCompile(`ALTER TABLE ([a-z_]+) RENAME TO`)
	want := map[string]bool{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join("..", "..", "migrations", e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		// Tables a migration renames away (rebuild-and-swap migrations:
		// create events_new, copy, drop old, rename to events) never
		// exist at migration head, so they are not core tables. Monthly
		// partitions (CREATE TABLE ... PARTITION OF) are children of a
		// listed parent, not core tables themselves.
		transient := map[string]bool{}
		for _, m := range renamedAway.FindAllStringSubmatch(string(raw), -1) {
			transient[m[1]] = true
		}
		for _, line := range strings.Split(string(raw), "\n") {
			if strings.Contains(line, "PARTITION OF") {
				continue
			}
			for _, m := range createTable.FindAllStringSubmatch(line, -1) {
				if !transient[m[1]] {
					want[m[1]] = true
				}
			}
		}
	}
	have := map[string]bool{}
	for _, name := range coreTables {
		if have[name] {
			t.Fatalf("coreTables lists %q twice", name)
		}
		have[name] = true
	}
	for name := range want {
		if !have[name] {
			t.Fatalf("coreTables missing %q from migrations; add it to coreTables", name)
		}
	}
	for name := range have {
		if !want[name] {
			t.Fatalf("coreTables lists %q but no migration creates it", name)
		}
	}
}

func TestBackupCLIRealPostgres(t *testing.T) {
	pool := testdb.New(t)
	ctx := context.Background()
	cfg := config{storage: "postgres", secretKey: validSecretKey()}

	var out bytes.Buffer
	if err := backupCLI(ctx, cfg, []string{"verify"}, pool, &out); err != nil {
		t.Fatalf("healthy migrated DB: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "verdict: PASS") {
		t.Fatalf("healthy migrated DB output:\n%s", out.String())
	}

	out.Reset()
	if err := backupCLI(ctx, cfg, []string{"verify", "--json"}, pool, &out); err != nil {
		t.Fatalf("--json healthy: %v\n%s", err, out.String())
	}
	var rep backupReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil || !rep.OK {
		t.Fatalf("--json report: err=%v %+v\n%s", err, rep, out.String())
	}

	// A dropped core table fails schema (and the CLI exits nonzero).
	if _, err := pool.Exec(ctx, `DROP TABLE tlsrpt_reports`); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	err := backupCLI(ctx, cfg, []string{"verify"}, pool, &out)
	if err == nil || !strings.Contains(out.String(), "FAIL schema:") || !strings.Contains(out.String(), "tlsrpt_reports") || !strings.Contains(out.String(), "verdict: FAIL") {
		t.Fatalf("dropped table: err=%v output:\n%s", err, out.String())
	}
}

func TestBackupVerifyMissingObjectRealPostgres(t *testing.T) {
	pool := testdb.New(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO projects (id, slug, name) VALUES ('prj_backup', 'backup-test', 'Backup Test')`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO inbound_messages (id, project_id, status, source, envelope_recipients, size_bytes, sha256, blob_key)
		VALUES ('in_backup', 'prj_backup', 'received', 'push', ARRAY['in@example.com'], 10, decode('00', 'hex'), 'inbound/prj_backup/in_backup')`); err != nil {
		t.Fatal(err)
	}
	// The row points at an object the (empty) bucket does not have.
	rep := verifyBackup(ctx, pgBackupDB{pool: pool}, &fakeBlobs{objects: map[string][]byte{}}, validSecretKey(), 20)
	c := checkByName(t, rep, "storage")
	if rep.OK || c.Status != "fail" || !strings.Contains(c.Detail, "inbound/prj_backup/in_backup") {
		t.Fatalf("missing object not failed against real pg pointers: %+v", rep.Checks)
	}
}

func TestBackupCLIArgErrors(t *testing.T) {
	cfg := config{storage: "postgres", secretKey: validSecretKey()}
	for _, args := range [][]string{nil, {"restore"}, {"verify", "--bogus"}, {"verify", "extra"}} {
		var out bytes.Buffer
		if err := backupCLI(context.Background(), cfg, args, nil, &out); err == nil {
			t.Fatalf("args %v: want usage error", args)
		}
	}
}
