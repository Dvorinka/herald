package settings

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestResolvePrecedenceDriftAndRedaction(t *testing.T) {
	now := time.Now().UTC()
	env := map[string]string{
		"HERALD_LOG_LEVEL":     "warn",
		"HERALD_SMTP_HOST":     "env.smtp.local",
		"HERALD_SMTP_PASSWORD": "env-secret-password",
	}
	fileVals := map[string]string{
		"HERALD_TLS_PQ_MODE": "classic",
		"HERALD_SMTP_HOST":   "drifted.smtp.local",
	}
	overrides := map[string]StoredOverride{
		"tls_pq_mode":   {Key: "tls_pq_mode", Value: "strict", UpdatedAt: now, UpdatedBy: "usr_1"},
		"smtp_host":     {Key: "smtp_host", Value: "app.smtp.local", UpdatedAt: now, UpdatedBy: "usr_1"},
		"smtp_password": {Key: "smtp_password", Value: "super-secret-db", UpdatedAt: now, UpdatedBy: "usr_1"},
	}
	resolved, drifted := Resolve(overrides, func(k string) string { return env[k] }, fileVals)
	byK := map[string]ResolvedEntry{}
	for _, r := range resolved {
		byK[r.Key] = r
	}
	if byK["sms_daily_cap"].Source != SourceDefault || byK["sms_daily_cap"].Value != "5000" {
		t.Fatalf("expected default sms_daily_cap=5000, got %+v", byK["sms_daily_cap"])
	}
	if byK["log_level"].Source != SourceEnv || byK["log_level"].Value != "warn" {
		t.Fatalf("expected env log_level=warn, got %+v", byK["log_level"])
	}
	if byK["tls_pq_mode"].Source != SourceOverride || byK["tls_pq_mode"].Value != "strict" || !byK["tls_pq_mode"].Drifted || byK["tls_pq_mode"].RestartRequired {
		t.Fatalf("unexpected tls_pq_mode resolution: %+v", byK["tls_pq_mode"])
	}
	if byK["smtp_host"].Source != SourceOverride || !byK["smtp_host"].RestartRequired || !byK["smtp_host"].Drifted {
		t.Fatalf("unexpected smtp_host resolution: %+v", byK["smtp_host"])
	}
	if byK["smtp_password"].Value != "" || !byK["smtp_password"].SecretSet {
		t.Fatalf("secret leaked or secret_set wrong: %+v", byK["smtp_password"])
	}
	if len(drifted) != 3 {
		t.Fatalf("expected 3 drifted keys, got %v", drifted)
	}
	// LayeredGetenv respects DB override over process env and leaves bootstrap keys untouched.
	layer := LayeredGetenv(map[string]StoredOverride{
		"database_url": {Key: "database_url", Value: "postgres://evil"},
		"log_level":    {Key: "log_level", Value: "debug"},
	}, func(k string) string {
		if k == "HERALD_DATABASE_URL" {
			return "postgres://real"
		}
		return env[k]
	})
	if layer("HERALD_DATABASE_URL") != "postgres://real" {
		t.Fatalf("bootstrap key was overridden")
	}
	if layer("HERALD_LOG_LEVEL") != "debug" {
		t.Fatalf("non-bootstrap override did not win")
	}
}

func TestSyncEnvFileAtomicPreservesCommentsPermissionsAndBackups(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "herald.env")
	initial := "# header comment\nCUSTOM_UNMANAGED=keep-me\nHERALD_LOG_LEVEL=warn\nHERALD_TLS_PQ_MODE=classic\n"
	if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}
	owned := OwnedEnvVars()

	res, err := SyncEnvFile(path, map[string]string{
		"HERALD_LOG_LEVEL": "debug",
		"HERALD_SMTP_HOST": "mail.example.com",
	}, owned)
	if err != nil || res.Status != SyncSynced {
		t.Fatalf("SyncEnvFile failed: res=%+v err=%v", res, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("env file mode=%o want 0600", info.Mode().Perm())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if !strings.Contains(text, "# header comment") || !strings.Contains(text, "CUSTOM_UNMANAGED=keep-me") {
		t.Fatalf("comments/unmanaged keys lost:\n%s", text)
	}
	if !strings.Contains(text, "HERALD_LOG_LEVEL=debug") || !strings.Contains(text, "HERALD_SMTP_HOST=mail.example.com") {
		t.Fatalf("updated/added keys missing:\n%s", text)
	}
	if strings.Contains(text, "HERALD_TLS_PQ_MODE") {
		t.Fatalf("unset owned key was not removed:\n%s", text)
	}

	// Symlink refusal.
	linkPath := filepath.Join(dir, "link.env")
	if err := os.Symlink(path, linkPath); err != nil {
		t.Fatal(err)
	}
	if res, err := SyncEnvFile(linkPath, map[string]string{"HERALD_LOG_LEVEL": "info"}, owned); err == nil || res.Status != SyncError {
		t.Fatalf("expected symlink refusal, got res=%+v err=%v", res, err)
	}

	// Backup retention capped at 5.
	for i := 0; i < 8; i++ {
		lvl := "info"
		if i%2 == 0 {
			lvl = "error"
		}
		if _, err := SyncEnvFile(path, map[string]string{"HERALD_LOG_LEVEL": lvl}, owned); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	baks := 0
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "herald.env.bak.") {
			baks++
		}
	}
	if baks > maxEnvBackups {
		t.Fatalf("expected <= %d backups, got %d", maxEnvBackups, baks)
	}

	// Concurrent writers never corrupt the file.
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			v := "info"
			if i%2 == 0 {
				v = "warn"
			}
			if _, err := SyncEnvFile(path, map[string]string{"HERALD_LOG_LEVEL": v}, owned); err != nil {
				t.Errorf("concurrent SyncEnvFile %d: %v", i, err)
			}
		}(i)
	}
	wg.Wait()
	parsed, err := ReadEnvFile(path)
	if err != nil || parsed["CUSTOM_UNMANAGED"] != "keep-me" {
		t.Fatalf("file corrupted after concurrent writes: parsed=%+v err=%v", parsed, err)
	}
}
