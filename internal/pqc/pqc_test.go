package pqc

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"testing"
	"time"
)

func TestParseTLSMode(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want TLSMode
	}{
		{"", TLSModeHybrid},
		{"hybrid", TLSModeHybrid},
		{"HYBRID", TLSModeHybrid},
		{"strict", TLSModeStrict},
		{"classic", TLSModeClassic},
	} {
		got, err := ParseTLSMode(tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("ParseTLSMode(%q) = (%q, %v), want %q", tc.in, got, err, tc.want)
		}
	}
	if _, err := ParseTLSMode("bogus"); err == nil {
		t.Fatal("expected invalid mode error")
	}
}

func selfSignedCert(t *testing.T) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pool
}

func TestLoopbackPQTLSHandshake(t *testing.T) {
	cert, pool := selfSignedCert(t)
	srvCfg := ServerTLSConfig(TLSModeStrict, &tls.Config{Certificates: []tls.Certificate{cert}})
	ln, err := tls.Listen("tcp", "127.0.0.1:0", srvCfg)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	done := make(chan struct{})
	go func() {
		defer close(done)
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		tc := c.(*tls.Conn)
		if err := tc.Handshake(); err == nil {
			_, _ = tc.Write([]byte("ok"))
		}
	}()

	cliCfg := ClientTLSConfig(TLSModeHybrid, &tls.Config{RootCAs: pool, ServerName: "127.0.0.1"})
	conn, err := tls.Dial("tcp", ln.Addr().String(), cliCfg)
	if err != nil {
		t.Fatalf("PQ TLS handshake failed: %v", err)
	}
	defer conn.Close()
	state := conn.ConnectionState()
	RecordHandshake(state)
	if !IsPQCurve(state.CurveID) {
		t.Fatalf("negotiated curve %s is not PQ", state.CurveID)
	}
	if state.CurveID != tls.X25519MLKEM768 {
		t.Fatalf("negotiated curve = %s, want X25519MLKEM768", state.CurveID)
	}
	pq, _ := HandshakeTotals()
	if pq == 0 {
		t.Fatal("expected PQ handshake counter > 0")
	}
	<-done

	// Strict PQ server must reject a classic-only client.
	ln2, err := tls.Listen("tcp", "127.0.0.1:0", srvCfg)
	if err != nil {
		t.Fatal(err)
	}
	defer ln2.Close()
	go func() {
		c, err := ln2.Accept()
		if err == nil {
			_ = c.(*tls.Conn).Handshake()
			_ = c.Close()
		}
	}()
	classicCli := ClientTLSConfig(TLSModeClassic, &tls.Config{RootCAs: pool, ServerName: "127.0.0.1"})
	if bad, err := tls.Dial("tcp", ln2.Addr().String(), classicCli); err == nil {
		_ = bad.Close()
		t.Fatal("strict PQ server accepted classic-only client")
	}
}

func TestHPKEEnvelopeRoundTripAndNegatives(t *testing.T) {
	pubEnc, privEnc, err := GenerateHPKEKeypair()
	if err != nil {
		t.Fatal(err)
	}
	pubEnc2, privEnc2, err := GenerateHPKEKeypair()
	if err != nil {
		t.Fatal(err)
	}
	pub, err := ParseHPKEPublicKey(pubEnc)
	if err != nil {
		t.Fatal(err)
	}
	priv, err := ParseHPKEPrivateKey(privEnc)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = ParseHPKEPublicKey(pubEnc2)
	priv2, err := ParseHPKEPrivateKey(privEnc2)
	if err != nil {
		t.Fatal(err)
	}

	plain := []byte("backup archive payload with sensitive secrets")
	aad := []byte("herald-backup:2027-01-01")
	env, err := SealEnvelope(pub, aad, plain)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(env, plain) {
		t.Fatal("envelope leaked plaintext")
	}
	got, err := OpenEnvelope(priv, aad, env)
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("OpenEnvelope failed: %v", err)
	}
	if _, err := OpenEnvelope(priv2, aad, env); err == nil {
		t.Fatal("opened with wrong private key")
	}
	if _, err := OpenEnvelope(priv, []byte("wrong-aad"), env); err == nil {
		t.Fatal("opened with wrong AAD")
	}
	if _, err := OpenEnvelope(priv, aad, env[:len(env)-2]); err == nil {
		t.Fatal("opened truncated envelope")
	}
}

func TestHPKEStreamRoundTripAndNegatives(t *testing.T) {
	pubEnc, privEnc, err := GenerateHPKEKeypair()
	if err != nil {
		t.Fatal(err)
	}
	pub, _ := ParseHPKEPublicKey(pubEnc)
	priv, _ := ParseHPKEPrivateKey(privEnc)
	aad := []byte("stream-test")

	// Multi-chunk (> 2 MiB) plus empty payload.
	for _, size := range []int{0, 13, hpkeChunkSize, hpkeChunkSize*2 + 77} {
		data := make([]byte, size)
		if size > 0 {
			_, _ = rand.Read(data)
		}
		var enc bytes.Buffer
		if err := SealStream(pub, aad, bytes.NewReader(data), &enc); err != nil {
			t.Fatalf("SealStream(%d): %v", size, err)
		}
		var dec bytes.Buffer
		if err := OpenStream(priv, aad, bytes.NewReader(enc.Bytes()), &dec); err != nil {
			t.Fatalf("OpenStream(%d): %v", size, err)
		}
		if !bytes.Equal(dec.Bytes(), data) {
			t.Fatalf("stream mismatch at size %d", size)
		}
		// Trailing byte must fail.
		corrupt := append(append([]byte(nil), enc.Bytes()...), 0x42)
		var out bytes.Buffer
		if err := OpenStream(priv, aad, bytes.NewReader(corrupt), &out); err == nil {
			t.Fatalf("accepted trailing garbage at size %d", size)
		}
		// Truncated stream must fail.
		if enc.Len() > 10 {
			out.Reset()
			if err := OpenStream(priv, aad, bytes.NewReader(enc.Bytes()[:enc.Len()-4]), &out); err == nil {
				t.Fatalf("accepted truncated stream at size %d", size)
			}
		}
	}
}

func TestMLDSA65SignVerify(t *testing.T) {
	pubEnc, privEnc, keyID, err := GenerateMLDSA65()
	if err != nil {
		t.Fatal(err)
	}
	kp, err := ParseMLDSA65PrivateKey(privEnc)
	if err != nil {
		t.Fatal(err)
	}
	if kp.KeyID != keyID || kp.PublicB64 != pubEnc {
		t.Fatalf("parsed keypair mismatch: id=%s/%s", kp.KeyID, keyID)
	}
	pub, pubID, err := ParseMLDSA65PublicKey(pubEnc)
	if err != nil || pubID != keyID {
		t.Fatalf("ParseMLDSA65PublicKey: id=%s err=%v", pubID, err)
	}
	msg := []byte("wh_123.1700000000.{\"type\":\"email.delivered\"}")
	sig, err := Sign(kp.Private, WebhookSignatureCtx, msg)
	if err != nil {
		t.Fatal(err)
	}
	if err := Verify(pub, WebhookSignatureCtx, msg, sig); err != nil {
		t.Fatalf("verify valid signature: %v", err)
	}
	if err := Verify(pub, AuditCheckpointSignCtx, msg, sig); err == nil {
		t.Fatal("signature verified across different context")
	}
	tampered := append([]byte(nil), msg...)
	tampered[0] ^= 1
	if err := Verify(pub, WebhookSignatureCtx, tampered, sig); err == nil {
		t.Fatal("tampered message verified")
	}
}
