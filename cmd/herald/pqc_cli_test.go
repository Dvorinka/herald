package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/pqc"
)

func TestPQKeygenAndBackupSealOpenCLI(t *testing.T) {
	dir := t.TempDir()
	var out bytes.Buffer
	if err := pqKeygenCLI([]string{"--type", "hpke", "--json"}, &out); err != nil {
		t.Fatal(err)
	}
	var kp struct {
		PublicKey  string `json:"public_key"`
		PrivateKey string `json:"private_key"`
	}
	if err := json.Unmarshal(out.Bytes(), &kp); err != nil {
		t.Fatalf("decode hpke keygen: %v", err)
	}
	if !strings.HasPrefix(kp.PublicKey, "hpqpk1_") || !strings.HasPrefix(kp.PrivateKey, "hpqsk1_") {
		t.Fatalf("unexpected key prefixes: %+v", kp)
	}

	plainPath := filepath.Join(dir, "dump.sql")
	sealedPath := filepath.Join(dir, "dump.sql.hpq")
	openedPath := filepath.Join(dir, "dump.opened.sql")
	privPath := filepath.Join(dir, "backup.key")
	want := []byte("-- postgres dump\nCREATE TABLE t(id int);\n")
	if err := os.WriteFile(plainPath, want, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(privPath, []byte(kp.PrivateKey), 0o600); err != nil {
		t.Fatal(err)
	}

	out.Reset()
	if err := backupSealCLI([]string{"--public-key", kp.PublicKey, "--in", plainPath, "--out", sealedPath}, &out); err != nil {
		t.Fatalf("backup seal: %v", err)
	}
	sealedBytes, err := os.ReadFile(sealedPath)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealedBytes, []byte("postgres dump")) {
		t.Fatal("sealed backup leaked plaintext")
	}

	// Reject bare private keys on argv.
	out.Reset()
	if err := backupOpenCLI([]string{"--private-key", kp.PrivateKey, "--in", sealedPath, "--out", openedPath}, &out); err == nil {
		t.Fatal("expected bare private key rejection")
	}

	out.Reset()
	if err := backupOpenCLI([]string{"--private-key", "@" + privPath, "--in", sealedPath, "--out", openedPath}, &out); err != nil {
		t.Fatalf("backup open: %v", err)
	}
	got, err := os.ReadFile(openedPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("opened backup mismatch: got %q", got)
	}

	// ML-DSA-65 keygen.
	out.Reset()
	if err := pqKeygenCLI([]string{"--type", "mldsa65", "--json"}, &out); err != nil {
		t.Fatal(err)
	}
	var sigKP struct {
		KeyID      string `json:"key_id"`
		PublicKey  string `json:"public_key"`
		PrivateKey string `json:"private_key"`
	}
	if err := json.Unmarshal(out.Bytes(), &sigKP); err != nil {
		t.Fatal(err)
	}
	if sigKP.KeyID == "" || !strings.HasPrefix(sigKP.PublicKey, "hmldsa65pk_") || !strings.HasPrefix(sigKP.PrivateKey, "hmldsa65sk_") {
		t.Fatalf("unexpected mldsa65 keypair: %+v", sigKP)
	}
}

func TestDoctorPQCLI(t *testing.T) {
	var out bytes.Buffer
	env := func(k string) string {
		if k == "HERALD_TLS_PQ_MODE" {
			return "hybrid"
		}
		return ""
	}
	if err := doctorPQCLI(context.Background(), []string{"--json"}, env, &out); err != nil {
		t.Fatalf("doctor pq failed: %v\n%s", err, out.String())
	}
	var rep doctorReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("decode doctor pq: %v", err)
	}
	if !rep.OK {
		t.Fatalf("doctor pq report not ok: %+v", rep)
	}
}

func TestAuditVerifyCheckpointCLI(t *testing.T) {
	pubEnc, privEnc, keyID, err := pqc.GenerateMLDSA65()
	if err != nil {
		t.Fatal(err)
	}
	kp, err := pqc.ParseMLDSA65PrivateKey(privEnc)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	pubPath := filepath.Join(dir, "audit.pub")
	if err := os.WriteFile(pubPath, []byte(pubEnc), 0o600); err != nil {
		t.Fatal(err)
	}
	signedAt := "2027-01-02T00:00:00Z"
	canonical, _ := json.Marshal(struct {
		Seq        int64  `json:"seq"`
		RecordID   string `json:"record_id"`
		RecordHash string `json:"record_hash"`
		Count      int64  `json:"count"`
		SignedAt   string `json:"signed_at"`
	}{Seq: 5, RecordID: "aud_5", RecordHash: "abcd", Count: 5, SignedAt: signedAt})
	sig, err := pqc.Sign(kp.Private, pqc.AuditCheckpointSignCtx, canonical)
	if err != nil {
		t.Fatal(err)
	}
	cpMap := map[string]any{
		"seq": 5, "record_id": "aud_5", "record_hash": "abcd", "count": 5,
		"signed_at": signedAt, "signed": true, "algorithm": pqc.MLDSA65Algorithm,
		"context": pqc.AuditCheckpointSignCtx, "key_id": keyID,
		"signature": base64.StdEncoding.EncodeToString(sig),
	}
	cpBytes, _ := json.Marshal(cpMap)
	cpPath := filepath.Join(dir, "cp.json")
	if err := os.WriteFile(cpPath, cpBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := auditVerifyCheckpointCLI([]string{"--checkpoint", cpPath, "--public-key", "@" + pubPath, "--json"}, &out); err != nil {
		t.Fatalf("valid checkpoint rejected: %v\n%s", err, out.String())
	}
	// Tamper seq -> must fail.
	cpMap["seq"] = 6
	badBytes, _ := json.Marshal(cpMap)
	badPath := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(badPath, badBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := auditVerifyCheckpointCLI([]string{"--checkpoint", badPath, "--public-key", pubEnc}, &out); err == nil {
		t.Fatalf("tampered checkpoint accepted: %s", out.String())
	}
}
