package main

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"

	"github.com/Dvorinka/herald/internal/pqc"
	"github.com/Dvorinka/herald/internal/secret"
)

func readSecretOrFile(val string, allowStdin bool) (string, error) {
	if val == "-" {
		if !allowStdin {
			return "", errors.New("reading from stdin is not allowed for this flag")
		}
		b, err := io.ReadAll(io.LimitReader(cliStdin, 1<<20))
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(b)), nil
	}
	if strings.HasPrefix(val, "@") {
		p := strings.TrimPrefix(val, "@")
		b, err := os.ReadFile(p)
		if err != nil {
			return "", fmt.Errorf("read %s: %w", p, err)
		}
		return strings.TrimSpace(string(b)), nil
	}
	return strings.TrimSpace(val), nil
}

func pqKeygenCLI(args []string, stdout io.Writer) error {
	args, jsonOut := stripJSONFlag(args)
	f, err := parseFlags(args)
	if err != nil {
		return exitErr(exitUsage, err)
	}
	kind := strings.ToLower(strings.TrimSpace(f["type"]))
	if kind == "" {
		kind = "hpke"
	}
	switch kind {
	case "hpke":
		pub, priv, err := pqc.GenerateHPKEKeypair()
		if err != nil {
			return exitErr(exitGeneral, err)
		}
		if jsonOut {
			return json.NewEncoder(stdout).Encode(map[string]any{
				"type":        "hpke",
				"algorithm":   "MLKEM768-X25519/HKDF-SHA256/AES-256-GCM",
				"public_key":  pub,
				"private_key": priv,
			})
		}
		_, err = fmt.Fprintf(stdout, "algorithm: MLKEM768-X25519/HKDF-SHA256/AES-256-GCM\npublic_key: %s\nprivate_key: %s\n", pub, priv)
		return err
	case "mldsa65":
		pub, priv, keyID, err := pqc.GenerateMLDSA65()
		if err != nil {
			return exitErr(exitGeneral, err)
		}
		if jsonOut {
			return json.NewEncoder(stdout).Encode(map[string]any{
				"type":        "mldsa65",
				"algorithm":   pqc.MLDSA65Algorithm,
				"key_id":      keyID,
				"public_key":  pub,
				"private_key": priv,
			})
		}
		_, err = fmt.Fprintf(stdout, "algorithm: %s\nkey_id: %s\npublic_key: %s\nprivate_key: %s\n", pqc.MLDSA65Algorithm, keyID, pub, priv)
		return err
	default:
		return exitErr(exitUsage, fmt.Errorf("unknown --type %q (use hpke or mldsa65)", kind))
	}
}

func backupSealCLI(args []string, stdout io.Writer) error {
	f, err := parseFlags(args)
	if err != nil {
		return exitErr(exitUsage, err)
	}
	if f["public-key"] == "" {
		return exitErr(exitUsage, errors.New("usage: herald backup seal --public-key <hpqpk1_...|@file> [--in <file>] [--out <file>] [--aad <text>]"))
	}
	pubStr, err := readSecretOrFile(f["public-key"], false)
	if err != nil {
		return exitErr(exitUsage, err)
	}
	pub, err := pqc.ParseHPKEPublicKey(pubStr)
	if err != nil {
		return exitErr(exitUsage, err)
	}
	var in io.Reader = cliStdin
	if path := f["in"]; path != "" && path != "-" {
		file, err := os.Open(path)
		if err != nil {
			return exitErr(exitGeneral, err)
		}
		defer file.Close()
		in = file
	}
	var out io.Writer = stdout
	var outFile *os.File
	if path := f["out"]; path != "" && path != "-" {
		outFile, err = os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		if err != nil {
			return exitErr(exitGeneral, err)
		}
		defer outFile.Close()
		out = outFile
	}
	aad := []byte(f["aad"])
	if len(aad) == 0 {
		aad = []byte("herald-backup-v1")
	}
	if err := pqc.SealStream(pub, aad, in, out); err != nil {
		return exitErr(exitGeneral, err)
	}
	if outFile != nil {
		if err := outFile.Sync(); err != nil {
			return exitErr(exitGeneral, err)
		}
		fmt.Fprintf(stdout, "sealed backup written to %s\n", f["out"])
	}
	return nil
}

func backupOpenCLI(args []string, stdout io.Writer) error {
	f, err := parseFlags(args)
	if err != nil {
		return exitErr(exitUsage, err)
	}
	if f["private-key"] == "" {
		return exitErr(exitUsage, errors.New("usage: herald backup open --private-key <@file|-> [--in <file>] [--out <file>] [--aad <text>]"))
	}
	if !strings.HasPrefix(f["private-key"], "@") && f["private-key"] != "-" {
		return exitErr(exitUsage, errors.New("pass --private-key as @path or - (stdin) so private keys never appear in process arguments"))
	}
	privStr, err := readSecretOrFile(f["private-key"], true)
	if err != nil {
		return exitErr(exitUsage, err)
	}
	priv, err := pqc.ParseHPKEPrivateKey(privStr)
	if err != nil {
		return exitErr(exitUsage, err)
	}
	var in io.Reader = cliStdin
	if path := f["in"]; path != "" && path != "-" {
		file, err := os.Open(path)
		if err != nil {
			return exitErr(exitGeneral, err)
		}
		defer file.Close()
		in = file
	}
	var out io.Writer = stdout
	var outFile *os.File
	if path := f["out"]; path != "" && path != "-" {
		outFile, err = os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		if err != nil {
			return exitErr(exitGeneral, err)
		}
		defer outFile.Close()
		out = outFile
	}
	aad := []byte(f["aad"])
	if len(aad) == 0 {
		aad = []byte("herald-backup-v1")
	}
	if err := pqc.OpenStream(priv, aad, in, out); err != nil {
		return exitErr(exitGeneral, err)
	}
	if outFile != nil {
		if err := outFile.Sync(); err != nil {
			return exitErr(exitGeneral, err)
		}
		fmt.Fprintf(stdout, "opened backup written to %s\n", f["out"])
	}
	return nil
}

func doctorPQCLI(ctx context.Context, args []string, getenv func(string) string, stdout io.Writer) error {
	args, jsonOut := stripJSONFlag(args)
	f, err := parseFlags(args)
	if err != nil {
		return exitErr(exitUsage, err)
	}
	var checks []doctorCheck
	add := func(name, status, detail string) {
		checks = append(checks, doctorCheck{Name: name, Status: status, Detail: detail})
	}

	mode, err := pqc.ParseTLSMode(getenv("HERALD_TLS_PQ_MODE"))
	if err != nil {
		add("tls_pq_mode", doctorFail, err.Error())
	} else {
		add("tls_pq_mode", doctorPass, fmt.Sprintf("mode=%s", mode))
	}

	if pub, priv, err := pqc.GenerateHPKEKeypair(); err != nil {
		add("hpke_mlkem768_x25519", doctorFail, err.Error())
	} else if pk, err := pqc.ParseHPKEPublicKey(pub); err != nil {
		add("hpke_mlkem768_x25519", doctorFail, err.Error())
	} else if sk, err := pqc.ParseHPKEPrivateKey(priv); err != nil {
		add("hpke_mlkem768_x25519", doctorFail, err.Error())
	} else if ct, err := pqc.SealEnvelope(pk, []byte("probe"), []byte("ok")); err != nil {
		add("hpke_mlkem768_x25519", doctorFail, err.Error())
	} else if pt, err := pqc.OpenEnvelope(sk, []byte("probe"), ct); err != nil || string(pt) != "ok" {
		add("hpke_mlkem768_x25519", doctorFail, "envelope round-trip failed")
	} else {
		add("hpke_mlkem768_x25519", doctorPass, "MLKEM768-X25519/HKDF-SHA256/AES-256-GCM available")
	}

	if _, priv, keyID, err := pqc.GenerateMLDSA65(); err != nil {
		add("mldsa65", doctorFail, err.Error())
	} else if kp, err := pqc.ParseMLDSA65PrivateKey(priv); err != nil {
		add("mldsa65", doctorFail, err.Error())
	} else if sig, err := pqc.Sign(kp.Private, "probe", []byte("ok")); err != nil {
		add("mldsa65", doctorFail, err.Error())
	} else if err := pqc.Verify(kp.Public, "probe", []byte("ok"), sig); err != nil {
		add("mldsa65", doctorFail, err.Error())
	} else {
		add("mldsa65", doctorPass, fmt.Sprintf("FIPS 204 ML-DSA-65 available (self-test key_id=%s)", keyID))
	}

	if strings.TrimSpace(getenv("HERALD_SECRET_KEYS")) != "" {
		if kr, err := secret.ParseKeyring(getenv("HERALD_SECRET_KEY"), getenv("HERALD_SECRET_KEYS")); err != nil {
			add("keyring", doctorFail, err.Error())
		} else {
			add("keyring", doctorPass, fmt.Sprintf("versioned keyring active (%d keys, active=%s)", len(kr.KeyIDs()), kr.ActiveID()))
		}
	} else if strings.TrimSpace(getenv("HERALD_SECRET_KEY")) != "" {
		add("keyring", doctorWarn, "legacy single HERALD_SECRET_KEY in use; configure HERALD_SECRET_KEYS for staged rotation")
	} else {
		add("keyring", doctorWarn, "no HERALD_SECRET_KEY/HERALD_SECRET_KEYS set in environment")
	}

	if target := strings.TrimSpace(f["target"]); target != "" {
		host, port, err := net.SplitHostPort(target)
		if err != nil {
			host = target
			port = "443"
		}
		addr := net.JoinHostPort(host, port)
		d := net.Dialer{Timeout: 5 * time.Second}
		dialCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		conn, err := (&tls.Dialer{
			NetDialer: &d,
			Config:    pqc.ClientTLSConfig(mode, &tls.Config{ServerName: host}),
		}).DialContext(dialCtx, "tcp", addr)
		if err != nil {
			add("tls_probe", doctorFail, fmt.Sprintf("connect %s failed: %v", addr, err))
		} else {
			tc, ok := conn.(*tls.Conn)
			if !ok {
				_ = conn.Close()
				add("tls_probe", doctorFail, fmt.Sprintf("connect %s did not return TLS connection", addr))
			} else {
				state := tc.ConnectionState()
				_ = tc.Close()
				pqc.RecordHandshake(state)
				if pqc.IsPQCurve(state.CurveID) {
					add("tls_probe", doctorPass, fmt.Sprintf("%s negotiated %s (%s)", addr, tls.VersionName(state.Version), pqc.CurveLabel(state.CurveID)))
				} else {
					add("tls_probe", doctorWarn, fmt.Sprintf("%s negotiated classical %s (%s)", addr, tls.VersionName(state.Version), pqc.CurveLabel(state.CurveID)))
				}
			}
		}
	}

	rep := doctorReport{Checks: checks}
	rep.OK = rep.failed() == 0
	if jsonOut {
		if err := json.NewEncoder(stdout).Encode(rep); err != nil {
			return err
		}
	} else {
		fmt.Fprintln(stdout, "herald doctor pq")
		for _, c := range rep.Checks {
			fmt.Fprintf(stdout, "%s %s: %s\n", strings.ToUpper(c.Status), c.Name, c.Detail)
		}
		if rep.OK {
			fmt.Fprintln(stdout, "verdict: PASS")
		} else {
			fmt.Fprintf(stdout, "verdict: FAIL (%d of %d checks failed)\n", rep.failed(), len(rep.Checks))
		}
	}
	if !rep.OK {
		return errors.New("doctor pq found failing checks")
	}
	return nil
}

// auditVerifyCheckpointCLI verifies an ML-DSA-65 signed audit checkpoint JSON
// document offline (no database required):
//
//	herald audit verify-checkpoint --checkpoint <file|-> --public-key <hmldsa65pk_...|@file> [--json]
func auditVerifyCheckpointCLI(args []string, stdout io.Writer) error {
	args, jsonOut := stripJSONFlag(args)
	f, err := parseFlags(args)
	if err != nil {
		return exitErr(exitUsage, err)
	}
	cpPath := strings.TrimSpace(f["checkpoint"])
	pubSpec := strings.TrimSpace(f["public-key"])
	if cpPath == "" || pubSpec == "" {
		return exitErr(exitUsage, errors.New("usage: herald audit verify-checkpoint --checkpoint <file|-> --public-key <hmldsa65pk_...|@file> [--json]"))
	}
	var cpBytes []byte
	if cpPath == "-" {
		cpBytes, err = io.ReadAll(io.LimitReader(cliStdin, 1<<20))
	} else {
		cpBytes, err = os.ReadFile(cpPath)
	}
	if err != nil {
		return fmt.Errorf("read checkpoint: %w", err)
	}
	var cp struct {
		Seq        int64  `json:"seq"`
		RecordID   string `json:"record_id"`
		RecordHash string `json:"record_hash"`
		Count      int64  `json:"count"`
		SignedAt   string `json:"signed_at"`
		Signed     bool   `json:"signed"`
		Algorithm  string `json:"algorithm"`
		Context    string `json:"context"`
		KeyID      string `json:"key_id"`
		Signature  string `json:"signature"`
	}
	if err := json.Unmarshal(cpBytes, &cp); err != nil {
		return fmt.Errorf("parse checkpoint json: %w", err)
	}
	pubStr, err := readSecretOrFile(pubSpec, false)
	if err != nil {
		return fmt.Errorf("read public key: %w", err)
	}
	pub, keyID, err := pqc.ParseMLDSA65PublicKey(pubStr)
	if err != nil {
		return err
	}
	writeResult := func(ok bool, detail string) error {
		if jsonOut {
			_ = json.NewEncoder(stdout).Encode(map[string]any{
				"ok": ok, "key_id": keyID, "seq": cp.Seq, "count": cp.Count, "detail": detail,
			})
		} else if ok {
			fmt.Fprintf(stdout, "PASS audit checkpoint verified (seq=%d count=%d key_id=%s)\n", cp.Seq, cp.Count, keyID)
		} else {
			fmt.Fprintf(stdout, "FAIL audit checkpoint invalid: %s\n", detail)
		}
		if !ok {
			return fmt.Errorf("audit checkpoint verification failed: %s", detail)
		}
		return nil
	}
	if !cp.Signed || cp.Signature == "" {
		return writeResult(false, "checkpoint is unsigned")
	}
	if cp.Algorithm != "" && cp.Algorithm != pqc.MLDSA65Algorithm {
		return writeResult(false, fmt.Sprintf("unsupported algorithm %q", cp.Algorithm))
	}
	if cp.Context != "" && cp.Context != pqc.AuditCheckpointSignCtx {
		return writeResult(false, fmt.Sprintf("unexpected signing context %q", cp.Context))
	}
	if cp.KeyID != "" && cp.KeyID != keyID {
		return writeResult(false, fmt.Sprintf("key_id mismatch (checkpoint=%s key=%s)", cp.KeyID, keyID))
	}
	sig, err := base64.StdEncoding.DecodeString(cp.Signature)
	if err != nil {
		return writeResult(false, fmt.Sprintf("invalid base64 signature: %v", err))
	}
	canonical, err := json.Marshal(struct {
		Seq        int64  `json:"seq"`
		RecordID   string `json:"record_id"`
		RecordHash string `json:"record_hash"`
		Count      int64  `json:"count"`
		SignedAt   string `json:"signed_at"`
	}{
		Seq:        cp.Seq,
		RecordID:   cp.RecordID,
		RecordHash: cp.RecordHash,
		Count:      cp.Count,
		SignedAt:   cp.SignedAt,
	})
	if err != nil {
		return err
	}
	if err := pqc.Verify(pub, pqc.AuditCheckpointSignCtx, canonical, sig); err != nil {
		return writeResult(false, err.Error())
	}
	return writeResult(true, "signature valid")
}
