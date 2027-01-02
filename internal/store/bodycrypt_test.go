package store

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"sync"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/blobstore"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/testdb"
)

type memBlobStore struct {
	mu   sync.Mutex
	data map[string][]byte
}

func (m *memBlobStore) Put(_ context.Context, key string, body []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[key] = append([]byte(nil), body...)
	return nil
}

func (m *memBlobStore) Get(_ context.Context, key string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.data[key]
	if !ok {
		return nil, ErrNotFound
	}
	return append([]byte(nil), b...), nil
}

func (m *memBlobStore) Delete(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.data, key)
	return nil
}

func (m *memBlobStore) List(_ context.Context, prefix string) ([]blobstore.Object, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var objs []blobstore.Object
	for k, v := range m.data {
		if strings.HasPrefix(k, prefix) {
			objs = append(objs, blobstore.Object{Key: k, Size: int64(len(v))})
		}
	}
	return objs, nil
}

func testKeyring(t *testing.T) *secret.Keyring {
	t.Helper()
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		t.Fatal(err)
	}
	kr, err := secret.ParseKeyring("", "k1="+base64.StdEncoding.EncodeToString(raw[:]))
	if err != nil {
		t.Fatal(err)
	}
	return kr
}

func TestBodyEncryptionInboundByteaAndS3(t *testing.T) {
	pool := testdb.New(t)
	ctx := context.Background()
	kr := testKeyring(t)

	// 1. Bytea mode with per-project opt-in.
	st := New(pool, WithBodyCrypto(kr, false))
	encProj, _, _, err := st.CreateProject(ctx, "enc-bytea", "Encrypted", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	on := true
	if _, err := st.UpdateSecuritySettings(ctx, encProj.ID, SecuritySettingsUpdate{EncryptBodiesAtRest: &on}, EventActor{}); err != nil {
		t.Fatal(err)
	}
	raw := []byte("From: a@example.com\r\nTo: b@example.com\r\nSubject: Secret\r\n\r\nTop secret body")
	sum := sha256.Sum256(raw)
	msg, dup, err := st.StoreInboundRaw(ctx, encProj.ID, "api", []string{"b@example.com"}, raw, sum[:], sum[:], nil, "", "")
	if err != nil || dup {
		t.Fatalf("StoreInboundRaw dup=%v err=%v", dup, err)
	}
	var storedRaw []byte
	if err := pool.QueryRow(ctx, `SELECT raw FROM inbound_messages WHERE id = $1`, msg.ID).Scan(&storedRaw); err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(storedRaw, []byte("hbenc1:")) {
		t.Fatalf("expected hbenc1: prefix in DB bytea, got %q", storedRaw[:min(16, len(storedRaw))])
	}
	if bytes.Contains(storedRaw, []byte("Top secret body")) {
		t.Fatal("plaintext leaked in stored inbound raw bytea")
	}
	got, err := st.GetInboundRaw(ctx, encProj.ID, msg.ID)
	if err != nil {
		t.Fatalf("GetInboundRaw: %v", err)
	}
	if !bytes.Equal(got, raw) {
		t.Fatalf("decrypted inbound raw mismatch: got %q want %q", got, raw)
	}

	// Legacy plaintext row stays readable.
	plainProj, _, _, err := st.CreateProject(ctx, "plain-bytea", "Plain", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	msgPlain, _, err := st.StoreInboundRaw(ctx, plainProj.ID, "api", []string{"b@example.com"}, raw, sum[:], sum[:], nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	var storedPlain []byte
	if err := pool.QueryRow(ctx, `SELECT raw FROM inbound_messages WHERE id = $1`, msgPlain.ID).Scan(&storedPlain); err != nil {
		t.Fatal(err)
	}
	if bytes.HasPrefix(storedPlain, []byte("hbenc1:")) {
		t.Fatal("opt-in project should not encrypt when flag is false")
	}
	if gotPlain, err := st.GetInboundRaw(ctx, plainProj.ID, msgPlain.ID); err != nil || !bytes.Equal(gotPlain, raw) {
		t.Fatalf("legacy plaintext read failed: err=%v", err)
	}

	// 2. S3 blobstore mode: decrypt runs BEFORE sha256 verification.
	blobs := &memBlobStore{data: map[string][]byte{}}
	stS3 := New(pool, WithBlobStore(blobs), WithBodyCrypto(kr, true))
	s3Raw := []byte("From: s@example.com\r\nSubject: S3\r\n\r\nObject store secret")
	s3Sum := sha256.Sum256(s3Raw)
	msgS3, _, err := stS3.StoreInboundRaw(ctx, plainProj.ID, "api", []string{"b@example.com"}, s3Raw, s3Sum[:], s3Sum[:], nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if msgS3.BlobKey == nil {
		t.Fatal("expected blob key")
	}
	objBytes := blobs.data[*msgS3.BlobKey]
	if !bytes.HasPrefix(objBytes, []byte("hbenc1:")) || bytes.Contains(objBytes, []byte("Object store secret")) {
		t.Fatalf("S3 object was not encrypted: len=%d", len(objBytes))
	}
	gotS3, err := stS3.GetInboundRaw(ctx, plainProj.ID, msgS3.ID)
	if err != nil || !bytes.Equal(gotS3, s3Raw) {
		t.Fatalf("GetInboundRaw S3 failed: err=%v equal=%v", err, bytes.Equal(gotS3, s3Raw))
	}

	// Missing keyring fails closed on hbenc1: rows.
	stNoKey := New(pool, WithBlobStore(blobs))
	if _, err := stNoKey.GetInboundRaw(ctx, plainProj.ID, msgS3.ID); err == nil {
		t.Fatal("expected error reading encrypted S3 body without keyring")
	}
}

func TestBodyEncryptionOutboundEmailFastAndGeneralPaths(t *testing.T) {
	pool := testdb.New(t)
	ctx := context.Background()
	kr := testKeyring(t)
	st := New(pool, WithBodyCrypto(kr, true))

	proj, _, _, err := st.CreateProject(ctx, "enc-out", "Encrypted Outbound", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	html := "<p>Confidential HTML</p>"
	text := "Confidential text"
	rawMIME := []byte("Subject: Raw\r\n\r\nConfidential MIME")

	// Fast path (no idempotency key, no attachments).
	emFast, _, err := st.CreateEmail(ctx, CreateEmailInput{
		ProjectID: proj.ID, Sender: "a@example.com", To: []string{"b@example.com"},
		Subject: "Fast", HTML: &html, Text: &text, RawMIME: rawMIME,
	})
	if err != nil {
		t.Fatal(err)
	}
	// General path (with idempotency key).
	emGen, _, err := st.CreateEmail(ctx, CreateEmailInput{
		ProjectID: proj.ID, Sender: "a@example.com", To: []string{"b@example.com"},
		Subject: "Gen", HTML: &html, Text: &text, RawMIME: rawMIME,
		IdempotencyKey: "idem-enc-1",
		BodyHash:       []byte("01234567890123456789012345678901"),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		id   string
	}{{"fast", emFast.ID}, {"general", emGen.ID}} {
		var dbHTML, dbText string
		var dbRaw []byte
		if err := pool.QueryRow(ctx, `SELECT html, text, raw_mime FROM emails WHERE id = $1`, tc.id).Scan(&dbHTML, &dbText, &dbRaw); err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(dbHTML, "hbenc1:") || strings.Contains(dbHTML, "Confidential") {
			t.Fatalf("%s: html not encrypted in DB: %q", tc.name, dbHTML)
		}
		if !strings.HasPrefix(dbText, "hbenc1:") || strings.Contains(dbText, "Confidential") {
			t.Fatalf("%s: text not encrypted in DB: %q", tc.name, dbText)
		}
		if !bytes.HasPrefix(dbRaw, []byte("hbenc1:")) || bytes.Contains(dbRaw, []byte("Confidential")) {
			t.Fatalf("%s: raw_mime not encrypted in DB", tc.name)
		}
		got, err := st.GetEmail(ctx, proj.ID, tc.id)
		if err != nil {
			t.Fatalf("%s: GetEmail: %v", tc.name, err)
		}
		if got.HTML == nil || *got.HTML != html || got.Text == nil || *got.Text != text {
			t.Fatalf("%s: decrypted email mismatch: html=%v text=%v", tc.name, got.HTML, got.Text)
		}
	}

	// Wrong-project scope fails decryption (HKDF AAD separation).
	other, _, _, err := st.CreateProject(ctx, "other-proj", "Other", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	var dbHTML string
	_ = pool.QueryRow(ctx, `SELECT html FROM emails WHERE id = $1`, emFast.ID).Scan(&dbHTML)
	if _, err := st.openBodyText(other.ID, "email_html", dbHTML); err == nil {
		t.Fatal("expected cross-project openBodyText to fail")
	}
}
