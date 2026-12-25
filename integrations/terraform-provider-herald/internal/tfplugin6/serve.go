package tfplugin6

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
)

const (
	// MagicCookieKey and MagicCookieValue are the Terraform provider handshake
	// cookie. Terraform sets the environment variable before launching a
	// provider binary; running the binary directly prints a helpful error.
	MagicCookieKey   = "TF_PLUGIN_MAGIC_COOKIE"
	MagicCookieValue = "d602bf8f470bc67ca7faa0386276bbdd4330efaf76d1a219cb4d6991ca9872b2"

	protocolCoreVersion = 1
	protocolVersion     = 6
)

// autoMTLS builds the server side of Terraform's automatic mTLS handshake:
// Terraform provides its client certificate in PLUGIN_CLIENT_CERT and reads
// our leaf certificate from the handshake line to trust it.
func autoMTLS(clientCertPEM string) (*tls.Config, string, error) {
	clientPool := x509.NewCertPool()
	if !clientPool.AppendCertsFromPEM([]byte(clientCertPEM)) {
		return nil, "", fmt.Errorf("parse client certificate")
	}
	key, err := ecdsa.GenerateKey(elliptic.P521(), rand.Reader)
	if err != nil {
		return nil, "", err
	}
	serialLimit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, serialLimit)
	if err != nil {
		return nil, "", err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "localhost", Organization: []string{"herald"}},
		NotBefore:             time.Now().Add(-30 * time.Second),
		NotAfter:              time.Now().Add(262980 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment | x509.KeyUsageKeyAgreement | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		DNSNames:              []string{"localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)
	if err != nil {
		return nil, "", err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, "", err
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, "", err
	}
	cfg := &tls.Config{
		Certificates: []tls.Certificate{cert},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    clientPool,
		RootCAs:      clientPool,
		MinVersion:   tls.VersionTLS12,
		ServerName:   "localhost",
	}
	return cfg, base64.RawStdEncoding.EncodeToString(der), nil
}

// Serve validates the handshake cookie, starts a tfplugin6 gRPC server on a
// loopback listener, and announces it on stdout using the Terraform plugin
// handshake line. It blocks until ctx is cancelled or the server stops.
func Serve(ctx context.Context, impl Server) error {
	if os.Getenv(MagicCookieKey) != MagicCookieValue {
		return fmt.Errorf("herald provider is a Terraform plugin and is not meant to be run directly")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("listen for terraform plugin: %w", err)
	}
	defer ln.Close()

	var tlsConfig *tls.Config
	var serverCert string
	if clientCert := os.Getenv("PLUGIN_CLIENT_CERT"); clientCert != "" {
		tlsConfig, serverCert, err = autoMTLS(clientCert)
		if err != nil {
			return fmt.Errorf("configure terraform plugin mTLS: %w", err)
		}
	}
	// Announce: coreProtocol|appProtocol|network|address|protocolType|cert
	fmt.Printf("%d|%d|%s|%s|grpc|%s\n", protocolCoreVersion, protocolVersion, ln.Addr().Network(), ln.Addr().String(), serverCert)
	_ = os.Stdout.Sync()

	opts := []grpc.ServerOption{
		grpc.ForceServerCodec(rawCodec{}),
		grpc.MaxRecvMsgSize(64 << 20),
		grpc.MaxSendMsgSize(64 << 20),
	}
	if tlsConfig != nil {
		opts = append(opts, grpc.Creds(credentials.NewTLS(tlsConfig)))
	}
	srv := grpc.NewServer(opts...)
	registerProviderServer(srv, impl)

	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
		done := make(chan struct{})
		go func() {
			srv.GracefulStop()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			srv.Stop()
		}
		return nil
	}
}
