// Package smtp is a clean-room RFC 5321/6409 SMTP client and server used by
// herald's MX and submission listeners. It supports EHLO/PIPELINING/SIZE,
// STARTTLS, implicit TLS, AUTH PLAIN/LOGIN, dot-stuffing and enhanced status
// codes without depending on third-party mail protocol libraries.
package smtp

import (
	"errors"
	"fmt"
	"io"
	"net"

	"github.com/Dvorinka/herald/internal/mailproto/sasl"
)

// EnhancedCode is an RFC 2034 three-value enhanced status code.
type EnhancedCode [3]int

// SMTPError is a protocol error carrying an SMTP status code and optional
// enhanced status code. Session callbacks may return it to control the reply.
type SMTPError struct {
	Code         int
	EnhancedCode EnhancedCode
	Message      string
}

func (e *SMTPError) Error() string {
	if e == nil {
		return ""
	}
	if e.EnhancedCode != (EnhancedCode{}) {
		return fmt.Sprintf("%d %d.%d.%d %s", e.Code, e.EnhancedCode[0], e.EnhancedCode[1], e.EnhancedCode[2], e.Message)
	}
	return fmt.Sprintf("%d %s", e.Code, e.Message)
}

// Session callback sentinel errors.
var (
	ErrAuthFailed        = errors.New("smtp: authentication failed")
	ErrAuthRequired      = errors.New("smtp: authentication required")
	ErrDataTooLarge      = errors.New("smtp: data too large")
	ErrTooManyRecipients = errors.New("smtp: too many recipients")
)

// MailOptions and RcptOptions are reserved for protocol options.
type MailOptions struct{}
type RcptOptions struct{}

// Session is one SMTP connection's transaction callbacks.
type Session interface {
	Mail(from string, opts *MailOptions) error
	Rcpt(to string, opts *RcptOptions) error
	Data(r io.Reader) error
	Reset()
	Logout() error
}

// AuthSession is a Session that supports SMTP AUTH.
type AuthSession interface {
	Session
	AuthMechanisms() []string
	Auth(mech string) (sasl.Server, error)
}

// Backend creates a Session for each connection.
type Backend interface {
	NewSession(c *Conn) (Session, error)
}

// Conn exposes the underlying connection and EHLO/HELO hostname to backends.
type Conn struct {
	srv      *Server
	conn     net.Conn
	hostname string
}

// Conn returns the current underlying network connection.
func (c *Conn) Conn() net.Conn {
	if c == nil {
		return nil
	}
	return c.conn
}

// Hostname returns the hostname supplied in EHLO/HELO.
func (c *Conn) Hostname() string {
	if c == nil {
		return ""
	}
	return c.hostname
}

// Logger matches log.Logger-style Printf/Println sinks.
type Logger interface {
	Printf(format string, args ...any)
	Println(args ...any)
}
