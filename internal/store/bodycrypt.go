package store

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"github.com/Dvorinka/herald/internal/secret"
)

// bodyEncPrefix marks application-level HKDF-scoped encrypted body payloads
// (both raw bytea/S3 objects and base64-wrapped text columns).
const bodyEncPrefix = "hbenc1:"

// WithBodyCrypto enables opt-in application-level encryption at rest for
// inbound raw MIME (bytea and S3) and outbound email bodies (`html`, `text`,
// `raw_mime`). When defaultEncrypt is false, only projects with
// `encrypt_bodies_at_rest = true` encrypt new bodies; existing plaintext rows
// remain readable.
func WithBodyCrypto(kr *secret.Keyring, defaultEncrypt bool) Option {
	return func(s *Store) {
		s.bodyKeyring = kr
		s.encryptBodiesDefault = defaultEncrypt
	}
}

func (s *Store) shouldEncryptBodies(ctx context.Context, projectID string) (bool, error) {
	if s.bodyKeyring == nil {
		return false, nil
	}
	if s.encryptBodiesDefault {
		return true, nil
	}
	var enabled bool
	if err := s.db.QueryRow(ctx, `SELECT encrypt_bodies_at_rest FROM projects WHERE id = $1`, projectID).Scan(&enabled); err != nil {
		return false, fmt.Errorf("read body encryption policy: %w", err)
	}
	return enabled, nil
}

func (s *Store) sealBodyBytes(projectID, purpose string, plain []byte) ([]byte, error) {
	if s.bodyKeyring == nil {
		return nil, errors.New("body encryption keyring is not configured")
	}
	sealed, err := s.bodyKeyring.SealScoped(projectID, purpose, plain)
	if err != nil {
		return nil, fmt.Errorf("seal body %s: %w", purpose, err)
	}
	out := make([]byte, len(bodyEncPrefix)+len(sealed))
	copy(out, bodyEncPrefix)
	copy(out[len(bodyEncPrefix):], sealed)
	return out, nil
}

func (s *Store) openBodyBytes(projectID, purpose string, stored []byte) ([]byte, error) {
	if !bytes.HasPrefix(stored, []byte(bodyEncPrefix)) {
		return stored, nil
	}
	if s.bodyKeyring == nil {
		return nil, fmt.Errorf("open body %s: encrypted payload present but keyring is not configured", purpose)
	}
	plain, err := s.bodyKeyring.OpenScoped(projectID, purpose, stored[len(bodyEncPrefix):])
	if err != nil {
		return nil, fmt.Errorf("open body %s: %w", purpose, err)
	}
	return plain, nil
}

func (s *Store) sealBodyText(projectID, purpose, plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	if s.bodyKeyring == nil {
		return "", errors.New("body encryption keyring is not configured")
	}
	sealed, err := s.bodyKeyring.SealScoped(projectID, purpose, []byte(plain))
	if err != nil {
		return "", fmt.Errorf("seal body %s: %w", purpose, err)
	}
	return bodyEncPrefix + base64.StdEncoding.EncodeToString(sealed), nil
}

func (s *Store) openBodyText(projectID, purpose, stored string) (string, error) {
	if !strings.HasPrefix(stored, bodyEncPrefix) {
		return stored, nil
	}
	raw, err := base64.StdEncoding.DecodeString(stored[len(bodyEncPrefix):])
	if err != nil || !bytes.HasPrefix(raw, []byte("v2:")) {
		// Not a base64 v2: envelope (for example a literal user body starting
		// with "hbenc1:"). Leave untouched for backward compatibility.
		return stored, nil
	}
	if s.bodyKeyring == nil {
		return "", fmt.Errorf("open body %s: encrypted payload present but keyring is not configured", purpose)
	}
	plain, err := s.bodyKeyring.OpenScoped(projectID, purpose, raw)
	if err != nil {
		return "", fmt.Errorf("open body %s: %w", purpose, err)
	}
	return string(plain), nil
}

func (s *Store) sealEmailBodies(ctx context.Context, projectID string, html, text *string, rawMIME []byte) (*string, *string, []byte, error) {
	enc, err := s.shouldEncryptBodies(ctx, projectID)
	if err != nil || !enc {
		return html, text, rawMIME, err
	}
	outHTML := html
	if html != nil && *html != "" {
		v, err := s.sealBodyText(projectID, "email_html", *html)
		if err != nil {
			return nil, nil, nil, err
		}
		outHTML = &v
	}
	outText := text
	if text != nil && *text != "" {
		v, err := s.sealBodyText(projectID, "email_text", *text)
		if err != nil {
			return nil, nil, nil, err
		}
		outText = &v
	}
	outRaw := rawMIME
	if len(rawMIME) > 0 {
		v, err := s.sealBodyBytes(projectID, "email_raw_mime", rawMIME)
		if err != nil {
			return nil, nil, nil, err
		}
		outRaw = v
	}
	return outHTML, outText, outRaw, nil
}
