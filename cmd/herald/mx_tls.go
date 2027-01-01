package main

import (
	"crypto/tls"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/Dvorinka/herald/internal/pqc"
)

const mxTLSReloadCheckInterval = 10 * time.Second

type reloadingCert struct {
	certFile    string
	keyFile     string
	log         *slog.Logger
	mu          sync.Mutex
	cert        *tls.Certificate
	certModTime time.Time
	keyModTime  time.Time
	lastCheck   time.Time
	now         func() time.Time
}

// newReloadingTLSConfig loads certFile and keyFile eagerly (failing fast on
// invalid startup config) and checks file modification times periodically so
// externally renewed certificates take effect without restarting Herald.
func newReloadingTLSConfig(certFile, keyFile string, log *slog.Logger) (*tls.Config, error) {
	rc, err := newReloadingCert(certFile, keyFile, log)
	if err != nil {
		return nil, err
	}
	return pqc.ServerTLSConfig("", &tls.Config{
		MinVersion:     tls.VersionTLS12,
		GetCertificate: rc.getCertificate,
	}), nil
}

func newReloadingCert(certFile, keyFile string, log *slog.Logger) (*reloadingCert, error) {
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, fmt.Errorf("smtp mx tls: %w", err)
	}
	ci, cerr := os.Stat(certFile)
	ki, kerr := os.Stat(keyFile)
	if cerr != nil {
		return nil, fmt.Errorf("smtp mx tls cert stat: %w", cerr)
	}
	if kerr != nil {
		return nil, fmt.Errorf("smtp mx tls key stat: %w", kerr)
	}
	return &reloadingCert{
		certFile:    certFile,
		keyFile:     keyFile,
		log:         log,
		cert:        &cert,
		certModTime: ci.ModTime(),
		keyModTime:  ki.ModTime(),
		lastCheck:   time.Now(),
		now:         time.Now,
	}, nil
}

func (rc *reloadingCert) getCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	now := rc.now()
	if !rc.lastCheck.IsZero() && now.Sub(rc.lastCheck) < mxTLSReloadCheckInterval {
		return rc.cert, nil
	}
	rc.lastCheck = now
	ci, cerr := os.Stat(rc.certFile)
	ki, kerr := os.Stat(rc.keyFile)
	if cerr != nil || kerr != nil {
		if rc.log != nil {
			rc.log.Warn("smtp mx tls stat failed; keeping previous certificate", "cert_err", cerr, "key_err", kerr)
		}
		return rc.cert, nil
	}
	if ci.ModTime().Equal(rc.certModTime) && ki.ModTime().Equal(rc.keyModTime) {
		return rc.cert, nil
	}
	next, err := tls.LoadX509KeyPair(rc.certFile, rc.keyFile)
	if err != nil {
		if rc.log != nil {
			rc.log.Warn("smtp mx tls reload failed; keeping previous certificate", "error", err)
		}
		return rc.cert, nil
	}
	rc.cert = &next
	rc.certModTime = ci.ModTime()
	rc.keyModTime = ki.ModTime()
	if rc.log != nil {
		rc.log.Info("smtp mx tls certificate reloaded", "cert_file", rc.certFile)
	}
	return rc.cert, nil
}
