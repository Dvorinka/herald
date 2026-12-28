package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func keyOf(fill byte) secret.Key {
	b := make([]byte, 32)
	for i := range b {
		b[i] = fill
	}
	k, err := secret.ParseKey(base64.StdEncoding.EncodeToString(b))
	if err != nil {
		panic(err)
	}
	return k
}

func b64Of(k secret.Key) string { return base64.StdEncoding.EncodeToString(k[:]) }

func TestSecretsRotateDryRunLiveAndIdempotent(t *testing.T) {
	pool := testdb.New(t)
	st := store.New(pool)
	ctx := context.Background()
	oldKey, newKey := keyOf(1), keyOf(2)

	project, _, _, err := st.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	legacySealed, err := secret.Seal(oldKey, []byte(`{"api_key":"sk-old"}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO providers (id, project_id, name, type, credentials_encrypted) VALUES ($1,$2,'p1','smtp',$3)`,
		"pv_rotate1", project.ID, legacySealed); err != nil {
		t.Fatal(err)
	}
	hookSealed, err := secret.Seal(oldKey, []byte("whsec-legacy"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO webhook_endpoints (id, project_id, url, events, secret_encrypted) VALUES ($1,$2,'https://example.com/hook',ARRAY['email.delivered'],$3)`,
		"we_rotate1", project.ID, hookSealed); err != nil {
		t.Fatal(err)
	}

	if _, err := pool.Exec(ctx, `INSERT INTO push_subscriptions (id, project_id, endpoint, keys_encrypted) VALUES ('pushsub_rotate', $1,'https://push.example.com/sub',$2)`, project.ID, legacySealed); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO webhook_endpoint_previous_secrets(endpoint_id, secret_encrypted, expires_at) VALUES ('we_rotate1', $1,now()+interval '1 day')`, hookSealed); err != nil {
		t.Fatal(err)
	}
	kr, err := secret.ParseKeyring(b64Of(oldKey), "k2="+b64Of(newKey)+",k1="+b64Of(oldKey))
	if err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	stats, err := runSecretsRotate(ctx, st, kr, true, &out)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Rotated != 4 {
		t.Fatalf("dry-run stats = %+v, want 4 would-rotate", stats)
	}
	// Dry-run must not write.
	var stored []byte
	if err := pool.QueryRow(ctx, `SELECT credentials_encrypted FROM providers WHERE id='pv_rotate1'`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if string(stored) != string(legacySealed) {
		t.Fatal("dry-run modified a row")
	}

	stats, err = runSecretsRotate(ctx, st, kr, false, &out)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Rotated != 4 {
		t.Fatalf("live stats = %+v, want 4 rotated", stats)
	}
	if err := pool.QueryRow(ctx, `SELECT credentials_encrypted FROM providers WHERE id='pv_rotate1'`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if string(stored[:3]) != "v1:" {
		t.Fatalf("rotated value = %q.., want v1: versioned", stored[:8])
	}
	plain, err := kr.Open(stored)
	if err != nil || string(plain) != `{"api_key":"sk-old"}` {
		t.Fatalf("rotated open: %q %v", plain, err)
	}
	// The old key alone can no longer open the rotated value via
	// secret.Open (versioned format is keyring-only by design).
	if _, err := secret.Open(oldKey, stored); err == nil {
		t.Fatal("legacy Open opened versioned ciphertext")
	}

	// Idempotent re-run: everything already current.
	stats, err = runSecretsRotate(ctx, st, kr, false, &out)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Rotated != 0 || stats.Current != 4 {
		t.Fatalf("re-run stats = %+v, want 0 rotated / 4 current", stats)
	}

	// Backup verify accepts HERALD_SECRET_KEYS and probe-decrypts a rotated row.
	rep := verifyBackupWithKeyring(ctx, pgBackupDB{pool: pool}, nil, b64Of(oldKey), "k2="+b64Of(newKey)+",k1="+b64Of(oldKey), 5)
	if !rep.OK {
		t.Fatalf("verifyBackupWithKeyring failed: %+v", rep)
	}
	if _, err := pool.Exec(ctx, `UPDATE push_subscriptions SET keys_encrypted = $1`, legacySealed); err != nil {
		t.Fatal(err)
	}
	rep = verifyBackupWithKeyring(ctx, pgBackupDB{pool: pool}, nil, "", "k2="+b64Of(newKey), 5)
	if rep.OK || checkByName(t, rep, "secret_decrypt").Status != "fail" {
		t.Fatal("backup accepted an unreadable push subscription")
	}
}
