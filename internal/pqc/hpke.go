package pqc

import (
	"bytes"
	"crypto/hpke"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	HPKEPublicPrefix  = "hpqpk1_"
	HPKEPrivatePrefix = "hpqsk1_"
	hpkeEnvelopeMagic = "hpqe1:"
	hpkeStreamMagic   = "hpqs1:"
	hpkeInfo          = "herald-pqc-hpke-v1"
	hpkeChunkSize     = 1 << 20 // 1 MiB plaintext per stream frame
	hpkeMaxFrameBytes = hpkeChunkSize + 1024
)

var (
	hpkeKEM  = hpke.MLKEM768X25519()
	hpkeKDF  = hpke.HKDFSHA256()
	hpkeAEAD = hpke.AES256GCM()
)

// GenerateHPKEKeypair creates a hybrid MLKEM768-X25519 (X-Wing) keypair.
func GenerateHPKEKeypair() (pubEncoded, privEncoded string, err error) {
	priv, err := hpkeKEM.GenerateKey()
	if err != nil {
		return "", "", fmt.Errorf("generate hpke key: %w", err)
	}
	privBytes, err := priv.Bytes()
	if err != nil {
		return "", "", fmt.Errorf("serialize hpke private key: %w", err)
	}
	pubBytes := priv.PublicKey().Bytes()
	return HPKEPublicPrefix + base64.RawURLEncoding.EncodeToString(pubBytes),
		HPKEPrivatePrefix + base64.RawURLEncoding.EncodeToString(privBytes), nil
}

// ParseHPKEPublicKey decodes an hpqpk1_ encoded hybrid public key.
func ParseHPKEPublicKey(encoded string) (hpke.PublicKey, error) {
	raw, ok := strings.CutPrefix(strings.TrimSpace(encoded), HPKEPublicPrefix)
	if !ok || raw == "" {
		return nil, fmt.Errorf("HPKE public key must start with %s", HPKEPublicPrefix)
	}
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return nil, fmt.Errorf("decode HPKE public key: %w", err)
	}
	pk, err := hpkeKEM.NewPublicKey(b)
	if err != nil {
		return nil, fmt.Errorf("invalid HPKE public key: %w", err)
	}
	return pk, nil
}

// ParseHPKEPrivateKey decodes an hpqsk1_ encoded hybrid private key.
func ParseHPKEPrivateKey(encoded string) (hpke.PrivateKey, error) {
	raw, ok := strings.CutPrefix(strings.TrimSpace(encoded), HPKEPrivatePrefix)
	if !ok || raw == "" {
		return nil, fmt.Errorf("HPKE private key must start with %s", HPKEPrivatePrefix)
	}
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return nil, fmt.Errorf("decode HPKE private key: %w", err)
	}
	sk, err := hpkeKEM.NewPrivateKey(b)
	if err != nil {
		return nil, fmt.Errorf("invalid HPKE private key: %w", err)
	}
	return sk, nil
}

// SealEnvelope encrypts plaintext with hybrid MLKEM768-X25519 HPKE and binds aad.
// Wire format: "hpqe1:" + uint16be(len(enc)) + enc + ciphertext.
func SealEnvelope(pub hpke.PublicKey, aad, plaintext []byte) ([]byte, error) {
	if pub == nil {
		return nil, errors.New("hpke public key is required")
	}
	enc, sender, err := hpke.NewSender(pub, hpkeKDF, hpkeAEAD, []byte(hpkeInfo))
	if err != nil {
		return nil, fmt.Errorf("hpke sender: %w", err)
	}
	ct, err := sender.Seal(aad, plaintext)
	if err != nil {
		return nil, fmt.Errorf("hpke seal: %w", err)
	}
	var out bytes.Buffer
	out.Grow(len(hpkeEnvelopeMagic) + 2 + len(enc) + len(ct))
	out.WriteString(hpkeEnvelopeMagic)
	_ = binary.Write(&out, binary.BigEndian, uint16(len(enc)))
	out.Write(enc)
	out.Write(ct)
	return out.Bytes(), nil
}

// OpenEnvelope decrypts an hpqe1: hybrid HPKE envelope and verifies aad.
func OpenEnvelope(priv hpke.PrivateKey, aad, envelope []byte) ([]byte, error) {
	if priv == nil {
		return nil, errors.New("hpke private key is required")
	}
	if !bytes.HasPrefix(envelope, []byte(hpkeEnvelopeMagic)) {
		return nil, errors.New("invalid HPKE envelope header")
	}
	rest := envelope[len(hpkeEnvelopeMagic):]
	if len(rest) < 2 {
		return nil, errors.New("truncated HPKE envelope")
	}
	encLen := int(binary.BigEndian.Uint16(rest[:2]))
	rest = rest[2:]
	if encLen == 0 || len(rest) <= encLen {
		return nil, errors.New("truncated HPKE encapsulated key")
	}
	enc, ct := rest[:encLen], rest[encLen:]
	recip, err := hpke.NewRecipient(enc, priv, hpkeKDF, hpkeAEAD, []byte(hpkeInfo))
	if err != nil {
		return nil, fmt.Errorf("hpke recipient: %w", err)
	}
	plain, err := recip.Open(aad, ct)
	if err != nil {
		return nil, errors.New("hpke open failed (wrong key or tampered ciphertext)")
	}
	return plain, nil
}

func chunkAAD(base []byte, seq uint64, final byte) []byte {
	out := make([]byte, len(base)+9)
	copy(out, base)
	binary.BigEndian.PutUint64(out[len(base):len(base)+8], seq)
	out[len(base)+8] = final
	return out
}

// SealStream encrypts r to w using hybrid MLKEM768-X25519 HPKE in authenticated
// 1 MiB frames bound to sequence number and final-frame marker.
func SealStream(pub hpke.PublicKey, aad []byte, r io.Reader, w io.Writer) error {
	if pub == nil {
		return errors.New("hpke public key is required")
	}
	enc, sender, err := hpke.NewSender(pub, hpkeKDF, hpkeAEAD, []byte(hpkeInfo))
	if err != nil {
		return fmt.Errorf("hpke stream sender: %w", err)
	}
	var hdr [len(hpkeStreamMagic) + 2]byte
	copy(hdr[:], hpkeStreamMagic)
	binary.BigEndian.PutUint16(hdr[len(hpkeStreamMagic):], uint16(len(enc)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if _, err := w.Write(enc); err != nil {
		return err
	}

	buf := make([]byte, hpkeChunkSize)
	var lenBuf [4]byte
	var seq uint64
	for {
		n, rerr := io.ReadFull(r, buf)
		switch {
		case rerr == io.EOF:
			// Emit authenticated final empty frame so truncation is detectable.
			ct, err := sender.Seal(chunkAAD(aad, seq, 1), nil)
			if err != nil {
				return fmt.Errorf("hpke seal final frame: %w", err)
			}
			binary.BigEndian.PutUint32(lenBuf[:], uint32(len(ct)))
			if _, err := w.Write(lenBuf[:]); err != nil {
				return err
			}
			_, err = w.Write(ct)
			return err
		case rerr == io.ErrUnexpectedEOF:
			ct, err := sender.Seal(chunkAAD(aad, seq, 1), buf[:n])
			if err != nil {
				return fmt.Errorf("hpke seal final frame: %w", err)
			}
			binary.BigEndian.PutUint32(lenBuf[:], uint32(len(ct)))
			if _, err := w.Write(lenBuf[:]); err != nil {
				return err
			}
			_, err = w.Write(ct)
			return err
		case rerr != nil:
			return rerr
		default:
			ct, err := sender.Seal(chunkAAD(aad, seq, 0), buf[:n])
			if err != nil {
				return fmt.Errorf("hpke seal frame: %w", err)
			}
			binary.BigEndian.PutUint32(lenBuf[:], uint32(len(ct)))
			if _, err := w.Write(lenBuf[:]); err != nil {
				return err
			}
			if _, err := w.Write(ct); err != nil {
				return err
			}
			seq++
		}
	}
}

// OpenStream decrypts an hpqs1: hybrid HPKE stream from r to w, rejecting
// truncation, reordering, trailing garbage, wrong keys, or tampered AAD.
func OpenStream(priv hpke.PrivateKey, aad []byte, r io.Reader, w io.Writer) error {
	if priv == nil {
		return errors.New("hpke private key is required")
	}
	var hdr [len(hpkeStreamMagic) + 2]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return errors.New("truncated HPKE stream header")
	}
	if string(hdr[:len(hpkeStreamMagic)]) != hpkeStreamMagic {
		return errors.New("invalid HPKE stream header")
	}
	encLen := int(binary.BigEndian.Uint16(hdr[len(hpkeStreamMagic):]))
	if encLen == 0 || encLen > 4096 {
		return errors.New("invalid HPKE encapsulated key length")
	}
	enc := make([]byte, encLen)
	if _, err := io.ReadFull(r, enc); err != nil {
		return errors.New("truncated HPKE encapsulated key")
	}
	recip, err := hpke.NewRecipient(enc, priv, hpkeKDF, hpkeAEAD, []byte(hpkeInfo))
	if err != nil {
		return fmt.Errorf("hpke stream recipient: %w", err)
	}

	var lenBuf [4]byte
	var seq uint64
	for {
		if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
			return errors.New("truncated HPKE stream (missing final frame)")
		}
		frameLen := binary.BigEndian.Uint32(lenBuf[:])
		if frameLen == 0 || frameLen > hpkeMaxFrameBytes {
			return errors.New("invalid HPKE stream frame length")
		}
		ct := make([]byte, frameLen)
		if _, err := io.ReadFull(r, ct); err != nil {
			return errors.New("truncated HPKE stream frame")
		}
		// Try non-final first; if that fails, check whether this is the final frame.
		plain, err := recip.Open(chunkAAD(aad, seq, 0), ct)
		if err != nil {
			plain, err = recip.Open(chunkAAD(aad, seq, 1), ct)
			if err != nil {
				return errors.New("hpke stream open failed (wrong key or tampered frame)")
			}
			if len(plain) > 0 {
				if _, werr := w.Write(plain); werr != nil {
					return werr
				}
			}
			// Reject trailing bytes after the authenticated final frame.
			var extra [1]byte
			if n, _ := r.Read(extra[:]); n > 0 {
				return errors.New("unexpected trailing bytes after HPKE stream end")
			}
			return nil
		}
		if len(plain) > 0 {
			if _, werr := w.Write(plain); werr != nil {
				return werr
			}
		}
		seq++
	}
}
