// Package smtpd is herald's opt-in SMTP MX listener. It is receive-only:
// recipients are accepted only for domains marked receiving, the raw message
// is committed through the shared inbound accept path, and DATA is answered
// 250 only after that commit.
package smtpd

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/mail"
	"strings"
	"sync"
	"time"

	gosmtp "github.com/emersion/go-smtp"

	"github.com/Dvorinka/herald/internal/inbound"
	"github.com/Dvorinka/herald/internal/store"
)

const (
	defaultMaxMessageBytes     = 40 << 20
	defaultMaxRecipients       = 100
	defaultMaxConnectionsPerIP = 32
	acceptTimeout              = 30 * time.Second
)

type Options struct {
	Addr                string
	Domain              string
	TLSConfig           *tls.Config // nil means STARTTLS is not offered
	MaxMessageBytes     int64
	MaxRecipients       int
	MaxConnectionsPerIP int
}

type backend struct {
	st         *store.Store
	log        *slog.Logger
	maxMessage int64
	maxRcpts   int
	maxPerIP   int

	mu    sync.Mutex
	conns map[string]int
}

func New(st *store.Store, log *slog.Logger, opts Options) *gosmtp.Server {
	maxMessage := opts.MaxMessageBytes
	if maxMessage <= 0 {
		maxMessage = defaultMaxMessageBytes
	}
	maxRcpts := opts.MaxRecipients
	if maxRcpts <= 0 {
		maxRcpts = defaultMaxRecipients
	}
	maxPerIP := opts.MaxConnectionsPerIP
	if maxPerIP <= 0 {
		maxPerIP = defaultMaxConnectionsPerIP
	}
	b := &backend{st: st, log: log, maxMessage: maxMessage, maxRcpts: maxRcpts, maxPerIP: maxPerIP, conns: map[string]int{}}
	s := gosmtp.NewServer(b)
	s.Domain = opts.Domain
	s.TLSConfig = opts.TLSConfig
	s.MaxMessageBytes = maxMessage
	s.MaxRecipients = maxRcpts
	s.MaxLineLength = 1000
	s.ReadTimeout = 5 * time.Minute
	s.WriteTimeout = 5 * time.Minute
	s.ErrorLog = logWriter{log}
	return s
}

// Serve listens until ctx ends or the listener fails.
func Serve(ctx context.Context, st *store.Store, log *slog.Logger, opts Options) error {
	s := New(st, log, opts)
	ln, err := net.Listen("tcp", opts.Addr)
	if err != nil {
		return fmt.Errorf("smtp mx listen %s: %w", opts.Addr, err)
	}
	errc := make(chan error, 1)
	go func() { errc <- s.Serve(ln) }()
	log.Info("smtp mx listening", "addr", opts.Addr, "domain", opts.Domain, "starttls", opts.TLSConfig != nil)
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := s.Shutdown(shutdown); err != nil {
		log.WarnContext(ctx, "smtp mx shutdown", "error", err)
	}
	return nil
}

func smtpError(code int, enhanced [3]int, msg string) error {
	return &gosmtp.SMTPError{Code: code, EnhancedCode: gosmtp.EnhancedCode(enhanced), Message: msg}
}

type recipient struct {
	address   string
	projectID string
}

type session struct {
	b *backend

	ipKey string
	rcpts []recipient

	releaseOnce sync.Once
}

func remoteKey(c *gosmtp.Conn) string {
	addr := c.Conn().RemoteAddr()
	if tcp, ok := addr.(*net.TCPAddr); ok {
		return tcp.IP.String()
	}
	return addr.String()
}

func (b *backend) NewSession(c *gosmtp.Conn) (gosmtp.Session, error) {
	key := remoteKey(c)
	b.mu.Lock()
	if b.conns[key] >= b.maxPerIP {
		b.mu.Unlock()
		return nil, errors.New("too many concurrent connections from this address")
	}
	b.conns[key]++
	b.mu.Unlock()
	return &session{b: b, ipKey: key}, nil
}

func parseMailbox(arg string) (string, error) {
	addr, err := mail.ParseAddress(arg)
	if err != nil {
		return "", err
	}
	at := strings.LastIndexByte(addr.Address, '@')
	if at <= 0 || at == len(addr.Address)-1 {
		return "", fmt.Errorf("not a valid mailbox: %q", arg)
	}
	return addr.Address, nil
}

func recipientDomain(address string) string {
	return strings.ToLower(address[strings.LastIndexByte(address, '@')+1:])
}

func (s *session) Mail(from string, _ *gosmtp.MailOptions) error {
	if from == "" {
		s.rcpts = nil
		return nil
	}
	if _, err := parseMailbox(from); err != nil {
		return smtpError(553, [3]int{5, 1, 7}, "Sender address refused.")
	}
	s.rcpts = nil
	return nil
}

func (s *session) Rcpt(to string, _ *gosmtp.RcptOptions) error {
	if len(s.rcpts) >= s.b.maxRcpts {
		return smtpError(452, [3]int{4, 5, 3}, "Too many recipients.")
	}
	address, err := parseMailbox(to)
	if err != nil {
		return smtpError(553, [3]int{5, 1, 3}, "Recipient address refused.")
	}
	for _, existing := range s.rcpts {
		if existing.address == address {
			return nil
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	domain, err := s.b.st.ReceivingDomainByName(ctx, recipientDomain(address))
	if errors.Is(err, store.ErrNotFound) {
		return smtpError(550, [3]int{5, 7, 1}, "Recipient domain is not accepted here.")
	}
	if err != nil {
		s.b.log.Error("mx recipient domain lookup", "error", err)
		return smtpError(451, [3]int{4, 3, 0}, "Temporary local problem; try again later.")
	}
	s.rcpts = append(s.rcpts, recipient{address: address, projectID: domain.ProjectID})
	return nil
}

func (s *session) Data(r io.Reader) error {
	if len(s.rcpts) == 0 {
		return smtpError(503, [3]int{5, 5, 1}, "Send RCPT TO first.")
	}
	raw, err := io.ReadAll(io.LimitReader(r, s.b.maxMessage+1))
	if err != nil {
		if errors.Is(err, gosmtp.ErrDataTooLarge) {
			return smtpError(552, [3]int{5, 3, 4}, "Message exceeds the size limit.")
		}
		return smtpError(451, [3]int{4, 3, 0}, "Temporary local problem; try again later.")
	}
	if int64(len(raw)) > s.b.maxMessage {
		return smtpError(552, [3]int{5, 3, 4}, "Message exceeds the size limit.")
	}
	if len(raw) == 0 {
		return smtpError(552, [3]int{5, 3, 4}, "Empty message refused.")
	}

	byProject := map[string][]string{}
	var order []string
	for _, rcpt := range s.rcpts {
		if _, ok := byProject[rcpt.projectID]; !ok {
			order = append(order, rcpt.projectID)
		}
		byProject[rcpt.projectID] = append(byProject[rcpt.projectID], rcpt.address)
	}

	ctx, cancel := context.WithTimeout(context.Background(), acceptTimeout)
	defer cancel()
	var firstID string
	for _, projectID := range order {
		recipients := byProject[projectID]
		m, _, err := inbound.Accept(ctx, s.b.st, projectID, "smtp", recipients, raw)
		if err != nil {
			s.b.log.Error("mx accept inbound", "error", err)
			return smtpError(451, [3]int{4, 3, 0}, "Temporary local problem; try again later.")
		}
		if firstID == "" {
			firstID = m.ID
		}
	}
	if len(order) == 1 {
		return &gosmtp.SMTPError{Code: 250, EnhancedCode: gosmtp.EnhancedCode{2, 0, 0}, Message: "stored as " + firstID}
	}
	return &gosmtp.SMTPError{Code: 250, EnhancedCode: gosmtp.EnhancedCode{2, 0, 0}, Message: fmt.Sprintf("stored for %d projects as %s", len(order), firstID)}
}

func (s *session) Reset() {
	s.rcpts = nil
}

func (s *session) Logout() error {
	s.releaseOnce.Do(func() {
		s.b.mu.Lock()
		defer s.b.mu.Unlock()
		if s.b.conns[s.ipKey] <= 1 {
			delete(s.b.conns, s.ipKey)
		} else {
			s.b.conns[s.ipKey]--
		}
	})
	return nil
}

type logWriter struct{ log *slog.Logger }

func (w logWriter) Printf(format string, args ...any) {
	w.log.Warn(fmt.Sprintf(format, args...))
}

func (w logWriter) Println(args ...any) {
	w.log.Warn(fmt.Sprint(args...))
}
