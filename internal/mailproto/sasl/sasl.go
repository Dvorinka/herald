// Package sasl provides clean-room Simple Authentication and Security Layer
// mechanisms used by the herald SMTP endpoints. The mechanisms implemented
// are PLAIN (RFC 4616), LOGIN, CRAM-MD5 (RFC 2195) and ANONYMOUS (RFC 4505).
package sasl

import (
	"bytes"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// Mechanism names.
const (
	Plain     = "PLAIN"
	Login     = "LOGIN"
	CramMD5   = "CRAM-MD5"
	Anonymous = "ANONYMOUS"
)

// ErrInvalidResponse reports a malformed or unexpected client response.
var ErrInvalidResponse = errors.New("sasl: invalid client response")

// ErrAuthFailed reports invalid SASL credentials.
var ErrAuthFailed = errors.New("sasl: authentication failed")

// Client is the client side of a SASL exchange.
type Client interface {
	Start() (mech string, ir []byte, err error)
	Next(challenge []byte) (response []byte, err error)
}

// Server is the server side of a SASL exchange.
type Server interface {
	Next(response []byte) (challenge []byte, done bool, err error)
}

// --- PLAIN -----------------------------------------------------------------

type plainClient struct {
	identity, username, password string
}

// NewPlainClient returns a PLAIN client (RFC 4616).
func NewPlainClient(identity, username, password string) Client {
	return &plainClient{identity: identity, username: username, password: password}
}

func (c *plainClient) Start() (string, []byte, error) {
	if strings.ContainsRune(c.username, 0) || strings.ContainsRune(c.password, 0) || strings.ContainsRune(c.identity, 0) {
		return "", nil, errors.New("sasl: PLAIN credentials contain NUL")
	}
	ir := []byte(c.identity + "\x00" + c.username + "\x00" + c.password)
	return Plain, ir, nil
}

func (c *plainClient) Next([]byte) ([]byte, error) {
	return nil, errors.New("sasl: unexpected PLAIN challenge")
}

type plainServer struct {
	authenticate func(identity, username, password string) error
	done         bool
}

// NewPlainServer returns a server for the PLAIN mechanism. The callback is
// invoked once with the identity, username and password supplied by the
// client. A nil response from the client requests the credentials challenge.
func NewPlainServer(authenticate func(identity, username, password string) error) Server {
	return &plainServer{authenticate: authenticate}
}

func (s *plainServer) Next(response []byte) ([]byte, bool, error) {
	if s.done {
		return nil, true, ErrInvalidResponse
	}
	if response == nil {
		return []byte{}, false, nil
	}
	parts := bytes.Split(response, []byte{0})
	if len(parts) != 3 {
		return nil, false, fmt.Errorf("%w: PLAIN response needs two NUL separators", ErrInvalidResponse)
	}
	if s.authenticate != nil {
		if err := s.authenticate(string(parts[0]), string(parts[1]), string(parts[2])); err != nil {
			return nil, false, err
		}
	}
	s.done = true
	return nil, true, nil
}

// --- LOGIN -----------------------------------------------------------------

type loginClient struct {
	username, password string
	stage              int
}

// NewLoginClient returns a LOGIN client (draft-murchison-sasl-login).
func NewLoginClient(username, password string) Client {
	return &loginClient{username: username, password: password}
}

func (c *loginClient) Start() (string, []byte, error) {
	return Login, nil, nil
}

func (c *loginClient) Next([]byte) ([]byte, error) {
	switch c.stage {
	case 0:
		c.stage = 1
		return []byte(c.username), nil
	case 1:
		c.stage = 2
		return []byte(c.password), nil
	default:
		return nil, errors.New("sasl: unexpected LOGIN challenge")
	}
}

type loginServer struct {
	authenticate func(username, password string) error
	stage        int
	username     string
}

// NewLoginServer returns a server for the LOGIN mechanism. The initial
// response, when present, carries the username; without one the server prompts
// for 'Username:' and then 'Password:'.
func NewLoginServer(authenticate func(username, password string) error) Server {
	return &loginServer{authenticate: authenticate}
}

func (s *loginServer) Next(response []byte) ([]byte, bool, error) {
	switch s.stage {
	case 0:
		if len(response) > 0 {
			s.username = string(response)
			s.stage = 2
			return []byte("Password:"), false, nil
		}
		s.stage = 1
		return []byte("Username:"), false, nil
	case 1:
		s.username = string(response)
		s.stage = 2
		return []byte("Password:"), false, nil
	default:
		if s.authenticate != nil {
			if err := s.authenticate(s.username, string(response)); err != nil {
				return nil, false, err
			}
		}
		s.stage = 3
		return nil, true, nil
	}
}

// --- CRAM-MD5 --------------------------------------------------------------

type cramClient struct {
	username, password string
	done               bool
}

// NewCramMD5Client returns a CRAM-MD5 client (RFC 2195).
func NewCramMD5Client(username, password string) Client {
	return &cramClient{username: username, password: password}
}

func (c *cramClient) Start() (string, []byte, error) {
	return CramMD5, nil, nil
}

func (c *cramClient) Next(challenge []byte) ([]byte, error) {
	if c.done || len(challenge) == 0 {
		return nil, errors.New("sasl: invalid CRAM-MD5 challenge")
	}
	mac := hmac.New(md5.New, []byte(c.password))
	mac.Write(challenge)
	digest := hex.EncodeToString(mac.Sum(nil))
	c.done = true
	return []byte(c.username + " " + digest), nil
}

type cramServer struct {
	secret    func(username string) ([]byte, error)
	challenge []byte
	done      bool
}

// NewCramMD5Server returns a CRAM-MD5 server. The callback supplies the shared
// secret for a username.
func NewCramMD5Server(secret func(username string) ([]byte, error)) Server {
	return &cramServer{secret: secret}
}

func (s *cramServer) Next(response []byte) ([]byte, bool, error) {
	if s.done {
		return nil, true, ErrInvalidResponse
	}
	if s.challenge == nil {
		raw := make([]byte, 16)
		if _, err := rand.Read(raw); err != nil {
			return nil, false, err
		}
		s.challenge = []byte("<" + hex.EncodeToString(raw) + "@herald>")
		return s.challenge, false, nil
	}
	sp := bytes.LastIndexByte(response, ' ')
	if sp <= 0 || sp == len(response)-1 {
		return nil, false, fmt.Errorf("%w: CRAM-MD5 response missing digest", ErrInvalidResponse)
	}
	user := string(response[:sp])
	got := strings.ToLower(string(response[sp+1:]))
	secret := []byte("")
	if s.secret != nil {
		sec, err := s.secret(user)
		if err != nil {
			return nil, false, err
		}
		secret = sec
	}
	mac := hmac.New(md5.New, secret)
	mac.Write(s.challenge)
	want := hex.EncodeToString(mac.Sum(nil))
	if len(got) != len(want) || subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
		return nil, false, ErrAuthFailed
	}
	s.done = true
	return nil, true, nil
}

// --- ANONYMOUS -------------------------------------------------------------

type anonymousClient struct {
	trace string
}

// NewAnonymousClient returns an ANONYMOUS client (RFC 4505).
func NewAnonymousClient(trace string) Client {
	return &anonymousClient{trace: trace}
}

func (c *anonymousClient) Start() (string, []byte, error) {
	return Anonymous, []byte(c.trace), nil
}

func (c *anonymousClient) Next([]byte) ([]byte, error) {
	return nil, errors.New("sasl: unexpected ANONYMOUS challenge")
}

type anonymousServer struct {
	authenticate func(trace string) error
	done         bool
}

// NewAnonymousServer returns an ANONYMOUS server. The callback receives the
// optional trace string.
func NewAnonymousServer(authenticate func(trace string) error) Server {
	return &anonymousServer{authenticate: authenticate}
}

func (s *anonymousServer) Next(response []byte) ([]byte, bool, error) {
	if s.done {
		return nil, true, ErrInvalidResponse
	}
	if response == nil {
		return []byte{}, false, nil
	}
	if s.authenticate != nil {
		if err := s.authenticate(string(response)); err != nil {
			return nil, false, err
		}
	}
	s.done = true
	return nil, true, nil
}
