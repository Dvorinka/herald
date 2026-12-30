// Package submission is herald's SMTP submission service (port 587 with
// STARTTLS, port 465 with implicit TLS) for apps that only speak SMTP,
// per docs/transports.md ("Submission"). Login is any username with a
// send-only hk_ key as the password; the message then takes exactly the
// POST /v1/emails path: suppression check, outbox row, events. MAIL FROM
// must be on a verified sending domain of the key's project, and a
// delivery is acknowledged only after the email row is committed.
package submission

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/netip"
	"net/textproto"
	"strings"
	"sync"
	"time"

	"github.com/Dvorinka/herald/internal/mailproto/sasl"
	"github.com/Dvorinka/herald/internal/mailproto/smtp"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/messageid"
	"github.com/Dvorinka/herald/internal/provider"
	"github.com/Dvorinka/herald/internal/store"
)

const (
	defaultMaxMessageBytes     = 40 << 20 // same cap as every other source
	defaultMaxRecipients       = 100
	defaultMaxConnectionsPerIP = 32
	defaultMaxConnections      = 512
	maxWalkDepth               = 32
	maxAuthFailuresPerWindow   = 20
	authFailureWindowDuration  = 5 * time.Minute
	maxTrackedAuthIPs          = 1024
	acceptTimeout              = 30 * time.Second
)

type Options struct {
	Addr                string      // listen address, e.g. ":587"
	Domain              string      // greeting/EHLO name
	TLSConfig           *tls.Config // required: STARTTLS on 587, termination on 465
	ImplicitTLS         bool        // true wraps the listener in TLS (port 465)
	MaxMessageBytes     int64       // 0 uses the shared default
	MaxRecipients       int         // 0 uses the default
	MaxConnectionsPerIP int         // 0 uses the default (32)
	MaxConnections      int         // 0 uses the default (512)
}

type authFailureState struct {
	count   int
	resetAt time.Time
}

type backend struct {
	st         *store.Store
	log        *slog.Logger
	maxMessage int64
	maxRcpts   int
	maxPerIP   int

	mu        sync.Mutex
	conns     map[string]int
	authFails map[string]authFailureState
}

func New(st *store.Store, log *slog.Logger, opts Options) *smtp.Server {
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
	maxConns := opts.MaxConnections
	if maxConns <= 0 {
		maxConns = defaultMaxConnections
	}
	b := &backend{
		st: st, log: log, maxMessage: maxMessage, maxRcpts: maxRcpts, maxPerIP: maxPerIP,
		conns: map[string]int{}, authFails: map[string]authFailureState{},
	}
	s := smtp.NewServer(b)
	s.Domain = opts.Domain
	s.TLSConfig = opts.TLSConfig
	s.MaxMessageBytes = maxMessage
	s.MaxRecipients = maxRcpts
	s.MaxConnections = maxConns
	s.ErrorLog = logWriter{log}
	return s
}

// Serve listens until ctx ends or the listener fails. ImplicitTLS selects
// the port-465 behaviour (TLS from the first byte); otherwise the same
// certificate offers STARTTLS.
func Serve(ctx context.Context, st *store.Store, log *slog.Logger, opts Options) error {
	if opts.TLSConfig == nil {
		return errors.New("submission TLS certificate is not configured")
	}
	s := New(st, log, opts)
	var ln net.Listener
	var err error
	if opts.ImplicitTLS {
		ln, err = tls.Listen("tcp", opts.Addr, opts.TLSConfig)
	} else {
		ln, err = net.Listen("tcp", opts.Addr)
	}
	if err != nil {
		return fmt.Errorf("smtp submission listen %s: %w", opts.Addr, err)
	}
	errc := make(chan error, 1)
	go func() { errc <- s.Serve(ln) }()
	log.Info("smtp submission listening", "addr", opts.Addr, "domain", opts.Domain, "implicit_tls", opts.ImplicitTLS)
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := s.Shutdown(shutdown); err != nil {
		log.WarnContext(ctx, "smtp submission shutdown", "error", err)
	}
	return nil
}

// --- backend ---------------------------------------------------------------

func smtpError(code int, enhanced [3]int, msg string) error {
	return &smtp.SMTPError{Code: code, EnhancedCode: smtp.EnhancedCode(enhanced), Message: msg}
}

type session struct {
	b           *backend
	ipKey       string
	releaseOnce sync.Once
	projectID   string
	apiKeyID    string
	mode        string
	keyHash     []byte
	from        string
	rcpts       []string
}

func remoteIPKey(c *smtp.Conn) string {
	if c == nil || c.Conn() == nil || c.Conn().RemoteAddr() == nil {
		return "unknown"
	}
	addr := c.Conn().RemoteAddr()
	if tcp, ok := addr.(*net.TCPAddr); ok {
		return tcp.IP.String()
	}
	host, _, err := net.SplitHostPort(addr.String())
	if err == nil {
		return host
	}
	return addr.String()
}

func (b *backend) NewSession(c *smtp.Conn) (smtp.Session, error) {
	key := remoteIPKey(c)
	b.mu.Lock()
	if b.conns == nil {
		b.conns = map[string]int{}
	}
	if b.maxPerIP > 0 && b.conns[key] >= b.maxPerIP {
		b.mu.Unlock()
		return nil, smtpError(421, [3]int{4, 7, 0}, "Too many concurrent connections from this address.")
	}
	b.conns[key]++
	b.mu.Unlock()
	return &session{b: b, ipKey: key}, nil
}

func (b *backend) authThrottled(ip string) bool {
	now := time.Now()
	b.mu.Lock()
	defer b.mu.Unlock()
	st, ok := b.authFails[ip]
	if !ok {
		return false
	}
	if now.After(st.resetAt) {
		delete(b.authFails, ip)
		return false
	}
	return st.count >= maxAuthFailuresPerWindow
}

func (b *backend) recordAuthFailure(ip string) {
	now := time.Now()
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.authFails == nil {
		b.authFails = map[string]authFailureState{}
	}
	if len(b.authFails) >= maxTrackedAuthIPs {
		for k, v := range b.authFails {
			if now.After(v.resetAt) {
				delete(b.authFails, k)
			}
		}
		if len(b.authFails) >= maxTrackedAuthIPs {
			return
		}
	}
	st, ok := b.authFails[ip]
	if !ok || now.After(st.resetAt) {
		st = authFailureState{count: 1, resetAt: now.Add(authFailureWindowDuration)}
	} else {
		st.count++
	}
	b.authFails[ip] = st
}

func (b *backend) clearAuthFailure(ip string) {
	b.mu.Lock()
	delete(b.authFails, ip)
	b.mu.Unlock()
}

// AuthMechanisms offers PLAIN and LOGIN: credentials never cross the
// wire before STARTTLS (or implicit TLS), so both are safe here.
// LOGIN exists for clients that only implement it (much legacy
// software); the username is ignored exactly as in PLAIN — the
// password is the hk_ key.
func (s *session) AuthMechanisms() []string { return []string{sasl.Plain, sasl.Login} }

func (s *session) Auth(mech string) (sasl.Server, error) {
	authenticate := func(password string) error {
		if s.b.authThrottled(s.ipKey) {
			return smtpError(421, [3]int{4, 7, 0}, "Too many failed authentication attempts; try again later.")
		}
		if !apikey.Plausible(password) {
			s.b.recordAuthFailure(s.ipKey)
			return smtp.ErrAuthFailed
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		key, err := s.b.st.Authenticate(ctx, apikey.Hash(password))
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				s.b.recordAuthFailure(s.ipKey)
				return smtp.ErrAuthFailed
			}
			return err
		}
		// Send-only, strictly: a key that can do more is refused, so a
		// leaked app config cannot read mail (docs/transports.md). The
		// granular emails:send alone is the same privilege as send alone.
		if !apikey.SendOnly(key.Scopes) {
			s.b.recordAuthFailure(s.ipKey)
			return smtp.ErrAuthFailed
		}
		if len(key.AllowedCIDRs) > 0 {
			ip, err := netip.ParseAddr(s.ipKey)
			if err != nil || !apikey.IPAllowed(key.AllowedCIDRs, ip) {
				s.b.recordAuthFailure(s.ipKey)
				return smtp.ErrAuthFailed
			}
		}
		s.b.clearAuthFailure(s.ipKey)
		s.projectID = key.ProjectID
		s.apiKeyID = key.ID
		s.mode = key.Mode
		s.keyHash = apikey.Hash(password)
		return nil
	}
	switch mech {
	case sasl.Plain:
		return sasl.NewPlainServer(func(_, _, password string) error {
			return authenticate(password)
		}), nil
	case sasl.Login:
		return sasl.NewLoginServer(func(_, password string) error {
			return authenticate(password)
		}), nil
	default:
		return nil, fmt.Errorf("unsupported auth mechanism %q", mech)
	}
}

func parseMailbox(arg string) (string, error) {
	addr, err := mail.ParseAddress(arg)
	if err != nil {
		return "", err
	}
	at := strings.LastIndex(addr.Address, "@")
	if at <= 0 || at == len(addr.Address)-1 {
		return "", fmt.Errorf("not a valid mailbox: %q", arg)
	}
	return strings.ToLower(addr.Address), nil
}

func (s *session) Mail(from string, _ *smtp.MailOptions) error {
	if s.projectID == "" {
		return smtp.ErrAuthRequired
	}
	address, err := parseMailbox(from)
	if err != nil {
		return smtpError(553, [3]int{5, 1, 7}, "Sender address refused.")
	}
	domain := address[strings.LastIndex(address, "@")+1:]
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	d, err := s.b.st.DomainByName(ctx, s.projectID, domain)
	if errors.Is(err, store.ErrNotFound) || (err == nil && (d.Status != "verified" || !d.Sending)) {
		return smtpError(553, [3]int{5, 1, 8}, "Sender domain is not a verified sending domain.")
	}
	if err != nil {
		s.b.log.Error("submission domain lookup", "domain", domain, "error", err)
		return smtpError(451, [3]int{4, 3, 0}, "Temporary local problem; try again later.")
	}
	s.from = address
	s.rcpts = nil
	return nil
}

func (s *session) Rcpt(to string, _ *smtp.RcptOptions) error {
	if s.projectID == "" {
		return smtp.ErrAuthRequired
	}
	if s.from == "" {
		return smtpError(503, [3]int{5, 5, 1}, "Send MAIL FROM first.")
	}
	address, err := parseMailbox(to)
	if err != nil {
		return smtpError(553, [3]int{5, 1, 3}, "Recipient address refused.")
	}
	s.rcpts = append(s.rcpts, address)
	return nil
}

// parsed is the message split into the same shape POST /v1/emails takes.
type parsed struct {
	subject     string
	text        string
	html        string
	replyTo     *string
	headers     map[string]string
	messageID   string
	cc          []string
	attachments []store.Attachment
}

// Attachment caps mirror POST /v1/emails (prepareAttachments): at most 10
// per email, 5 MiB each decoded, 10 MiB together.
const (
	maxAttachments      = 10
	maxAttachmentBytes  = 5 << 20
	maxAttachmentsTotal = 10 << 20
)

var errAttachments = errors.New("attachments are not supported over submission yet")
var errTooManyAttachments = errors.New("too many attachments")
var errAttachmentTooLarge = errors.New("attachment too large")

func decodeBody(r io.Reader, cte string) ([]byte, error) {
	switch strings.ToLower(strings.TrimSpace(cte)) {
	case "", "7bit", "8bit", "binary":
		return io.ReadAll(r)
	case "quoted-printable":
		return io.ReadAll(quotedprintable.NewReader(r))
	case "base64":
		return io.ReadAll(base64.NewDecoder(base64.StdEncoding, r))
	default:
		return nil, fmt.Errorf("unsupported content-transfer-encoding %q", cte)
	}
}

func walkPart(r io.Reader, header textproto.MIMEHeader, out *parsed, depth int) error {
	if depth > maxWalkDepth {
		return errors.New("message MIME nesting depth exceeds limit")
	}
	ct := header.Get("Content-Type")
	mt, params, err := mime.ParseMediaType(ct)
	if ct == "" {
		mt = "text/plain"
	} else if err != nil {
		return fmt.Errorf("parse content type: %w", err)
	}
	if strings.HasPrefix(mt, "multipart/") {
		mr := multipart.NewReader(r, params["boundary"])
		for {
			p, err := mr.NextPart()
			if errors.Is(err, io.EOF) {
				return nil
			}
			if err != nil {
				return err
			}
			if err := walkPart(p, p.Header, out, depth+1); err != nil {
				return err
			}
		}
	}
	if disp, _, _ := mime.ParseMediaType(header.Get("Content-Disposition")); strings.EqualFold(disp, "attachment") {
		if len(out.attachments) >= maxAttachments {
			return errTooManyAttachments
		}
		body, err := decodeBody(io.LimitReader(r, maxAttachmentBytes+1), header.Get("Content-Transfer-Encoding"))
		if err != nil {
			return err
		}
		if int64(len(body)) > maxAttachmentBytes {
			return errAttachmentTooLarge
		}
		total := int64(len(body))
		for _, a := range out.attachments {
			total += int64(len(a.Content))
		}
		if total > maxAttachmentsTotal {
			return errAttachmentTooLarge
		}
		fn := attachmentFilename(header, params, len(out.attachments))
		out.attachments = append(out.attachments, store.Attachment{Filename: fn, ContentType: mt, Content: body})
		return nil
	}
	if header.Get("Content-Disposition") != "" {
		return errAttachments
	}
	switch mt {
	case "text/plain", "text/html":
		body, err := decodeBody(r, header.Get("Content-Transfer-Encoding"))
		if err != nil {
			return err
		}
		if mt == "text/plain" && out.text == "" {
			out.text = string(body)
		}
		if mt == "text/html" && out.html == "" {
			out.html = string(body)
		}
		return nil
	default:
		return errAttachments
	}
}

// attachmentFilename mirrors the API attachment filename rule (bare name,
// printable ASCII, at most 255 chars); a missing or unsafe name falls back
// to attachment-<n> rather than refusing the whole message.
func attachmentFilename(header textproto.MIMEHeader, ctParams map[string]string, n int) string {
	fn := ""
	if _, dp, err := mime.ParseMediaType(header.Get("Content-Disposition")); err == nil {
		fn = dp["filename"]
	}
	if fn == "" {
		fn = ctParams["name"]
	}
	fn = strings.TrimSpace(fn)
	ok := fn != "" && len(fn) <= 255 && !strings.ContainsAny(fn, "/\\\r\n") && !strings.ContainsRune(fn, '\x00')
	if ok {
		for _, r := range fn {
			if r < 32 || r > 126 {
				ok = false
				break
			}
		}
	}
	if !ok {
		return fmt.Sprintf("attachment-%d", n+1)
	}
	return fn
}

func parseMessage(raw []byte) (parsed, error) {
	msg, err := mail.ReadMessage(strings.NewReader(string(raw)))
	if err != nil {
		return parsed{}, err
	}
	out := parsed{subject: strings.TrimSpace(msg.Header.Get("Subject")), headers: map[string]string{}}
	if out.subject == "" || strings.ContainsAny(out.subject, "\r\n") || len(out.subject) > 998 {
		return out, errors.New("message needs one-line Subject header")
	}
	out.messageID = strings.TrimSpace(msg.Header.Get("Message-ID"))
	if rt := strings.TrimSpace(msg.Header.Get("Reply-To")); rt != "" {
		if addr, err := mail.ParseAddress(rt); err == nil {
			v := strings.ToLower(addr.Address)
			out.replyTo = &v
		}
	}
	for _, name := range []string{"Cc"} {
		for _, v := range msg.Header[name] {
			list, err := (&mail.AddressParser{}).ParseList(v)
			if err != nil {
				continue
			}
			for _, a := range list {
				out.cc = append(out.cc, strings.ToLower(a.Address))
			}
		}
	}
	skip := map[string]bool{
		"subject": true, "from": true, "to": true, "cc": true, "bcc": true,
		"reply-to": true, "date": true, "message-id": true, "mime-version": true,
		"content-type": true, "content-transfer-encoding": true, "content-disposition": true,
	}
	for name, values := range msg.Header {
		if skip[strings.ToLower(name)] || len(values) == 0 {
			continue
		}
		if v := strings.TrimSpace(values[0]); provider.ValidCustomHeader(name, v) {
			out.headers[name] = v
		}
	}
	if err := walkPart(msg.Body, textproto.MIMEHeader(msg.Header), &out, 0); err != nil {
		return out, err
	}
	if out.text == "" && out.html == "" {
		return out, errors.New("message has no text or HTML body")
	}
	return out, nil
}

func (s *session) Data(r io.Reader) error {
	if s.projectID == "" {
		return smtp.ErrAuthRequired
	}
	// Re-authenticate against the stored hash so a key revoked (or no
	// longer send-only) mid-session cannot queue further mail.
	{
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		key, err := s.b.st.Authenticate(ctx, s.keyHash)
		cancel()
		if err != nil || key.ID != s.apiKeyID || !apikey.SendOnly(key.Scopes) {
			return smtpError(535, [3]int{5, 7, 8}, "Authentication credentials were revoked or changed.")
		}
		s.mode = key.Mode
	}
	raw, err := io.ReadAll(io.LimitReader(r, s.b.maxMessage+1))
	if err != nil {
		return smtpError(451, [3]int{4, 3, 0}, "Temporary local problem; try again later.")
	}
	if int64(len(raw)) > s.b.maxMessage {
		return smtpError(552, [3]int{5, 3, 4}, "Message exceeds the size limit.")
	}
	p, err := parseMessage(raw)
	if errors.Is(err, errTooManyAttachments) {
		return smtpError(552, [3]int{5, 6, 0}, "At most 10 attachments per email.")
	}
	if errors.Is(err, errAttachmentTooLarge) {
		return smtpError(552, [3]int{5, 6, 0}, "Each attachment may decode to at most 5 MiB, and attachments together to at most 10 MiB.")
	}
	if errors.Is(err, errAttachments) {
		return smtpError(552, [3]int{5, 6, 0}, "Attachments are not supported over submission yet; send via the API.")
	}
	if err != nil {
		return smtpError(550, [3]int{5, 6, 0}, "Message could not be parsed: "+err.Error())
	}
	ccSet := map[string]bool{}
	for _, a := range p.cc {
		ccSet[a] = true
	}
	var to, cc []string
	seen := map[string]bool{}
	for _, rcpt := range s.rcpts {
		if seen[rcpt] {
			continue
		}
		seen[rcpt] = true
		if ccSet[rcpt] {
			cc = append(cc, rcpt)
		} else {
			to = append(to, rcpt)
		}
	}
	if len(s.rcpts) == 0 {
		return smtpError(503, [3]int{5, 5, 1}, "Send RCPT TO first.")
	}

	ctx, cancel := context.WithTimeout(context.Background(), acceptTimeout)
	defer cancel()
	all := append(append([]string{}, to...), cc...)
	hits, err := s.b.st.SuppressedAddresses(ctx, s.projectID, all)
	if err != nil {
		s.b.log.Error("submission suppression check", "error", err)
		return smtpError(451, [3]int{4, 3, 0}, "Temporary local problem; try again later.")
	}
	without := func(values []string) []string {
		out := []string{}
		for _, v := range values {
			if _, blocked := hits[v]; !blocked {
				out = append(out, v)
			}
		}
		return out
	}
	to, cc = without(to), without(cc)

	var textPtr, htmlPtr *string
	if p.text != "" {
		textPtr = &p.text
	}
	if p.html != "" {
		htmlPtr = &p.html
	}
	// Message-ID is submission's idempotency key (docs/transports.md):
	// the same Message-ID from the same project within 24h returns the
	// same email instead of queueing a second copy. Test and live keys use
	// separate namespaces so a test send never swallows a live send.
	var idemKey string
	var bodyHash []byte
	if p.messageID != "" {
		atts := make([]any, len(p.attachments))
		for i, a := range p.attachments {
			sum := sha256.Sum256(a.Content)
			atts[i] = map[string]any{"filename": a.Filename, "content_type": a.ContentType, "sha256": sum[:]}
		}
		canon, _ := json.Marshal(map[string]any{
			"from": s.from, "to": to, "cc": cc, "subject": p.subject, "text": p.text, "html": p.html, "attachments": atts,
		})
		h := sha256.Sum256(canon)
		bodyHash = h[:]
		idemKey = p.messageID
	}
	if s.mode != string(apikey.Test) {
		over, qerr := s.b.st.OrgQuotaExceeded(ctx, s.projectID)
		if qerr != nil {
			s.b.log.Error("submission quota check", "error", qerr)
			return smtpError(451, [3]int{4, 3, 0}, "Temporary local problem; try again later.")
		}
		if over {
			return smtpError(550, [3]int{5, 7, 0}, "Organization monthly message quota exceeded.")
		}
	}
	var callerMID string
	if p.messageID != "" && s.mode != string(apikey.Test) {
		cand := strings.TrimSpace(p.messageID)
		if !strings.HasPrefix(cand, "<") {
			cand = "<" + strings.Trim(cand, "<>") + ">"
		}
		if messageid.Valid(cand) {
			callerMID = cand
		}
	}
	e, _, err := s.b.st.CreateSubmissionEmail(ctx, s.keyHash, s.apiKeyID, store.CreateEmailInput{
		ProjectID: s.projectID, Mode: s.mode, APIKeyID: s.apiKeyID, Sender: s.from, MessageID: callerMID, Subject: p.subject, Text: textPtr, HTML: htmlPtr,
		ReplyTo: p.replyTo, Headers: p.headers, Tags: map[string]string{},
		To: to, CC: cc, Attachments: p.attachments, IdempotencyKey: idemKey, IdempotencyTransport: "smtp", BodyHash: bodyHash, Dropped: hits,
	})
	if errors.Is(err, store.ErrKeyRevoked) {
		return smtpError(535, [3]int{5, 7, 8}, "Authentication credentials were revoked or changed.")
	}
	if errors.Is(err, store.ErrIdempotencyConflict) || errors.Is(err, store.ErrMessageIDExists) {
		return smtpError(550, [3]int{5, 6, 0}, "This Message-ID was already used.")
	}
	if err != nil {
		s.b.log.Error("submission create email", "error", err)
		return smtpError(451, [3]int{4, 3, 0}, "Temporary local problem; try again later.")
	}
	// The SMTP server replies "250 OK" on nil; a 250 SMTPError carries the
	// email id in the reply text, as the transports contract asks.
	return &smtp.SMTPError{Code: 250, EnhancedCode: smtp.EnhancedCode{2, 0, 0}, Message: "queued as " + e.ID}
}

func (s *session) Reset() { s.from, s.rcpts = "", nil }
func (s *session) Logout() error {
	s.releaseOnce.Do(func() {
		s.b.mu.Lock()
		if s.b.conns[s.ipKey] <= 1 {
			delete(s.b.conns, s.ipKey)
		} else {
			s.b.conns[s.ipKey]--
		}
		s.b.mu.Unlock()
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
