package smtp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Dvorinka/herald/internal/mailproto/sasl"
)

const (
	defaultMaxMessageBytes = 40 << 20
	defaultMaxLineLength   = 1000
	defaultTimeout         = 5 * time.Minute
	defaultMaxConnections  = 512
)

// Server is a clean-room SMTP server.
type Server struct {
	Backend           Backend
	Domain            string
	TLSConfig         *tls.Config
	MaxMessageBytes   int64
	MaxRecipients     int
	MaxLineLength     int
	MaxConnections    int
	ReadTimeout       time.Duration
	WriteTimeout      time.Duration
	ErrorLog          Logger
	AllowInsecureAuth bool

	mu       sync.Mutex
	listener net.Listener
	conns    map[net.Conn]struct{}
	closed   bool
	wg       sync.WaitGroup
}

// NewServer constructs a server around backend.
func NewServer(b Backend) *Server {
	return &Server{
		Backend:         b,
		MaxMessageBytes: defaultMaxMessageBytes,
		MaxLineLength:   defaultMaxLineLength,
		ReadTimeout:     defaultTimeout,
		WriteTimeout:    defaultTimeout,
		conns:           map[net.Conn]struct{}{},
	}
}

func (s *Server) domain() string {
	if strings.TrimSpace(s.Domain) == "" {
		return "localhost"
	}
	return s.Domain
}

// Serve accepts connections until Close or Shutdown closes the server.
func (s *Server) Serve(l net.Listener) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = l.Close()
		return nil
	}
	s.listener = l
	if s.conns == nil {
		s.conns = map[net.Conn]struct{}{}
	}
	s.mu.Unlock()
	for {
		raw, err := l.Accept()
		if err != nil {
			s.mu.Lock()
			closed := s.closed
			s.mu.Unlock()
			if closed || errors.Is(err, net.ErrClosed) {
				s.wg.Wait()
				return nil
			}
			return err
		}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			_ = raw.Close()
			continue
		}
		maxConns := s.MaxConnections
		if maxConns <= 0 {
			maxConns = defaultMaxConnections
		}
		if len(s.conns) >= maxConns {
			s.mu.Unlock()
			_ = raw.SetWriteDeadline(time.Now().Add(2 * time.Second))
			_, _ = io.WriteString(raw, "421 4.7.0 Too many connections; try again later\r\n")
			_ = raw.Close()
			continue
		}
		s.conns[raw] = struct{}{}
		s.wg.Add(1)
		s.mu.Unlock()
		go func(c net.Conn) {
			defer s.wg.Done()
			defer func() {
				s.mu.Lock()
				delete(s.conns, c)
				s.mu.Unlock()
			}()
			s.serveConn(c)
		}(raw)
	}
}

// Close stops accepting connections, closes active ones and waits for their
// handlers to finish.
func (s *Server) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		s.wg.Wait()
		return nil
	}
	s.closed = true
	ln := s.listener
	conns := make([]net.Conn, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	s.mu.Unlock()
	if ln != nil {
		_ = ln.Close()
	}
	for _, c := range conns {
		_ = c.Close()
	}
	s.wg.Wait()
	return nil
}

// Shutdown closes the listener and waits for active connections until ctx is
// done, then closes the remaining connections.
func (s *Server) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	var ln net.Listener
	if !s.closed {
		s.closed = true
		ln = s.listener
	}
	conns := make([]net.Conn, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	s.mu.Unlock()
	if ln != nil {
		_ = ln.Close()
	}
	for _, c := range conns {
		_ = c.Close()
	}
	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type connState struct {
	srv       *Server
	raw       net.Conn
	conn      net.Conn
	br        *bufio.Reader
	bw        *bufio.Writer
	apiConn   *Conn
	tlsActive bool
	greeted   bool
	helo      string
	session   Session
	sessionOK bool
	inMail    bool
	rcptCount int
}

func (s *Server) logf(format string, args ...any) {
	if s.ErrorLog != nil {
		s.ErrorLog.Printf(format, args...)
	}
}

func (s *Server) serveConn(raw net.Conn) {
	_, alreadyTLS := raw.(*tls.Conn)
	cs := &connState{
		srv:       s,
		raw:       raw,
		conn:      raw,
		br:        bufio.NewReaderSize(raw, 4096),
		bw:        bufio.NewWriterSize(raw, 4096),
		apiConn:   &Conn{srv: s, conn: raw},
		tlsActive: alreadyTLS,
	}
	defer func() {
		if cs.sessionOK && cs.session != nil {
			_ = cs.session.Logout()
		}
		_ = cs.conn.Close()
		if cs.raw != cs.conn {
			_ = cs.raw.Close()
		}
	}()
	if err := cs.writeReply(220, EnhancedCode{}, s.domain()+" ESMTP herald"); err != nil {
		return
	}
	for {
		line, tooLong, err := cs.readLine(s.lineLimit())
		if err != nil {
			if err != io.EOF {
				s.logf("smtp connection read: %v", err)
			}
			return
		}
		if tooLong {
			if err := cs.writeReply(500, EnhancedCode{5, 5, 2}, "Line too long"); err != nil {
				return
			}
			continue
		}
		line = trimLineEnding(line)
		if line == "" {
			if err := cs.writeReply(500, EnhancedCode{5, 5, 2}, "Syntax error, command unrecognized"); err != nil {
				return
			}
			continue
		}
		cmd, arg := splitCommand(line)
		switch strings.ToUpper(cmd) {
		case "EHLO":
			if err := cs.handleHello(arg, true); err != nil {
				return
			}
		case "HELO":
			if err := cs.handleHello(arg, false); err != nil {
				return
			}
		case "STARTTLS":
			if err := cs.handleStartTLS(); err != nil {
				return
			}
		case "AUTH":
			if err := cs.handleAuth(arg); err != nil {
				return
			}
		case "MAIL":
			if err := cs.handleMail(arg); err != nil {
				return
			}
		case "RCPT":
			if err := cs.handleRcpt(arg); err != nil {
				return
			}
		case "DATA":
			if err := cs.handleData(); err != nil {
				return
			}
		case "RSET":
			cs.resetTransaction()
			if err := cs.writeReply(250, EnhancedCode{2, 0, 0}, "OK"); err != nil {
				return
			}
		case "NOOP":
			if err := cs.writeReply(250, EnhancedCode{2, 0, 0}, "OK"); err != nil {
				return
			}
		case "QUIT":
			_ = cs.writeReply(221, EnhancedCode{2, 0, 0}, "Bye")
			return
		case "VRFY":
			if err := cs.writeReply(252, EnhancedCode{2, 5, 0}, "Cannot VRFY user"); err != nil {
				return
			}
		case "EXPN":
			if err := cs.writeReply(502, EnhancedCode{5, 5, 1}, "Command not implemented"); err != nil {
				return
			}
		default:
			if err := cs.writeReply(500, EnhancedCode{5, 5, 2}, "Command unrecognized"); err != nil {
				return
			}
		}
	}
}

func (s *Server) lineLimit() int {
	if s.MaxLineLength <= 0 {
		return defaultMaxLineLength
	}
	return s.MaxLineLength
}

func (s *Server) maxMessage() int64 {
	if s.MaxMessageBytes <= 0 {
		return defaultMaxMessageBytes
	}
	return s.MaxMessageBytes
}

func (cs *connState) setReadDeadline() {
	if cs.srv.ReadTimeout > 0 && cs.conn != nil {
		_ = cs.conn.SetReadDeadline(time.Now().Add(cs.srv.ReadTimeout))
	}
}

func (cs *connState) setWriteDeadline() {
	if cs.srv.WriteTimeout > 0 && cs.conn != nil {
		_ = cs.conn.SetWriteDeadline(time.Now().Add(cs.srv.WriteTimeout))
	}
}

// readLine reads one CRLF/LF-terminated line up to limit bytes, continuing to
// drain the full line when it is too long. tooLong is true in that case.
func (cs *connState) readLine(limit int) (string, bool, error) {
	line, tooLong, _, err := readLineLimitedCRLF(cs, cs.br, limit)
	return line, tooLong, err
}

func readLineLimited(cs *connState, br *bufio.Reader, limit int) (string, bool, error) {
	line, tooLong, _, err := readLineLimitedCRLF(cs, br, limit)
	return line, tooLong, err
}

func readLineLimitedCRLF(cs *connState, br *bufio.Reader, limit int) (string, bool, bool, error) {
	if limit <= 0 {
		limit = defaultMaxLineLength
	}
	if cs != nil {
		cs.setReadDeadline()
	}
	var buf []byte
	tooLong := false
	var prev, last byte
	for {
		frag, err := br.ReadSlice('\n')
		if len(frag) > 0 {
			if len(frag) >= 2 {
				prev = frag[len(frag)-2]
				last = frag[len(frag)-1]
			} else {
				prev = last
				last = frag[0]
			}
			if len(buf)+len(frag) <= limit {
				buf = append(buf, frag...)
			} else {
				tooLong = true
			}
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		endsCRLF := prev == '\r' && last == '\n'
		if err != nil {
			return string(buf), tooLong, endsCRLF, err
		}
		return string(buf), tooLong, endsCRLF, nil
	}
}

func trimLineEnding(s string) string {
	s = strings.TrimSuffix(s, "\n")
	s = strings.TrimSuffix(s, "\r")
	return s
}

func splitCommand(line string) (string, string) {
	if i := strings.IndexAny(line, " \t"); i >= 0 {
		return line[:i], strings.TrimSpace(line[i+1:])
	}
	return line, ""
}

func (cs *connState) writeRaw(line string) error {
	cs.setWriteDeadline()
	if _, err := cs.bw.WriteString(line + "\r\n"); err != nil {
		return err
	}
	return cs.bw.Flush()
}

func formatReply(code int, ec EnhancedCode, msg string) string {
	msg = strings.ReplaceAll(strings.ReplaceAll(msg, "\r", " "), "\n", " ")
	if ec != (EnhancedCode{}) {
		return fmt.Sprintf("%d %d.%d.%d %s", code, ec[0], ec[1], ec[2], msg)
	}
	return fmt.Sprintf("%d %s", code, msg)
}

func (cs *connState) writeReply(code int, ec EnhancedCode, msg string) error {
	return cs.writeRaw(formatReply(code, ec, msg))
}

func (cs *connState) ensureSession(helo string) error {
	if cs.session == nil {
		if cs.srv.Backend == nil {
			return errors.New("smtp: no backend configured")
		}
		cs.apiConn.hostname = helo
		cs.apiConn.conn = cs.conn
		sess, err := cs.srv.Backend.NewSession(cs.apiConn)
		if err != nil {
			return err
		}
		cs.session = sess
		cs.sessionOK = true
	}
	cs.apiConn.hostname = helo
	cs.apiConn.conn = cs.conn
	return nil
}

func hasControlChar(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func (cs *connState) handleHello(arg string, extended bool) error {
	if arg == "" || hasControlChar(arg) {
		return cs.writeReply(501, EnhancedCode{5, 5, 2}, "Invalid domain name")
	}
	if err := cs.ensureSession(arg); err != nil {
		return cs.sendErrorReply(err)
	}
	cs.greeted = true
	cs.helo = arg
	cs.resetTransaction()
	if !extended {
		return cs.writeReply(250, EnhancedCode{2, 0, 0}, cs.srv.domain())
	}
	lines := []string{cs.srv.domain() + " Hello " + arg}
	lines = append(lines, "PIPELINING")
	lines = append(lines, "8BITMIME")
	lines = append(lines, fmt.Sprintf("SIZE %d", cs.srv.maxMessage()))
	if cs.srv.MaxRecipients > 0 {
		// not advertised as an extension; retained for symmetry
	}
	if cs.srv.TLSConfig != nil && !cs.tlsActive {
		lines = append(lines, "STARTTLS")
	}
	if mechs := cs.advertisedAuth(); len(mechs) > 0 {
		lines = append(lines, "AUTH "+strings.Join(mechs, " "))
	}
	for i, l := range lines {
		sep := byte('-')
		if i == len(lines)-1 {
			sep = ' '
		}
		if err := cs.writeRaw(fmt.Sprintf("250%c%s", sep, l)); err != nil {
			return err
		}
	}
	return nil
}

func (cs *connState) advertisedAuth() []string {
	if !cs.authAllowed() {
		return nil
	}
	as, ok := cs.session.(AuthSession)
	if !ok || cs.session == nil {
		return nil
	}
	var out []string
	for _, m := range as.AuthMechanisms() {
		m = strings.ToUpper(strings.TrimSpace(m))
		if m != "" {
			out = append(out, m)
		}
	}
	return out
}

func (cs *connState) authAllowed() bool {
	if cs.srv.TLSConfig != nil && !cs.tlsActive && !cs.srv.AllowInsecureAuth {
		return false
	}
	return true
}

func (cs *connState) resetTransaction() {
	cs.inMail = false
	cs.rcptCount = 0
	if cs.sessionOK && cs.session != nil {
		cs.session.Reset()
	}
}

func (cs *connState) handleStartTLS() error {
	if cs.srv.TLSConfig == nil {
		return cs.writeReply(502, EnhancedCode{5, 5, 1}, "STARTTLS is not supported")
	}
	if cs.tlsActive {
		return cs.writeReply(503, EnhancedCode{5, 5, 1}, "TLS is already active")
	}
	if err := cs.writeReply(220, EnhancedCode{2, 0, 0}, "Ready to start TLS"); err != nil {
		return err
	}
	base := cs.conn
	if cs.br.Buffered() > 0 {
		base = &bufferedConn{Conn: cs.conn, r: cs.br}
	}
	tconn := tls.Server(base, cs.srv.TLSConfig)
	if cs.srv.ReadTimeout > 0 || cs.srv.WriteTimeout > 0 {
		d := defaultTimeout
		if cs.srv.ReadTimeout > 0 {
			d = cs.srv.ReadTimeout
		}
		_ = tconn.SetDeadline(time.Now().Add(d))
	}
	if err := tconn.Handshake(); err != nil {
		cs.srv.logf("smtp starttls handshake: %v", err)
		return err
	}
	cs.conn = tconn
	cs.apiConn.conn = tconn
	cs.br = bufio.NewReaderSize(tconn, 4096)
	cs.bw = bufio.NewWriterSize(tconn, 4096)
	cs.tlsActive = true
	cs.greeted = false
	cs.helo = ""
	cs.resetTransaction()
	return nil
}

type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (b *bufferedConn) Read(p []byte) (int, error) { return b.r.Read(p) }

func (cs *connState) handleAuth(arg string) error {
	if !cs.greeted {
		return cs.writeReply(503, EnhancedCode{5, 5, 1}, "Send EHLO or HELO first")
	}
	if !cs.authAllowed() {
		return cs.writeReply(538, EnhancedCode{5, 7, 0}, "Encryption required for authentication")
	}
	as, ok := cs.session.(AuthSession)
	if !ok || cs.session == nil {
		return cs.writeReply(502, EnhancedCode{5, 5, 1}, "AUTH is not supported")
	}
	fields := strings.Fields(arg)
	if len(fields) == 0 || len(fields) > 2 {
		return cs.writeReply(501, EnhancedCode{5, 5, 2}, "Invalid AUTH syntax")
	}
	mech := strings.ToUpper(fields[0])
	supported := false
	for _, m := range as.AuthMechanisms() {
		if strings.EqualFold(strings.TrimSpace(m), mech) {
			supported = true
			break
		}
	}
	if !supported {
		return cs.writeReply(504, EnhancedCode{5, 5, 4}, "Unrecognized authentication type")
	}
	saslSrv, err := as.Auth(mech)
	if err != nil {
		return cs.sendAuthError(err)
	}
	var response []byte
	hasIR := len(fields) == 2
	if hasIR {
		if fields[1] == "=" {
			response = []byte{}
		} else {
			decoded, err := base64.StdEncoding.DecodeString(fields[1])
			if err != nil {
				return cs.writeReply(501, EnhancedCode{5, 5, 2}, "Invalid base64 AUTH response")
			}
			response = decoded
		}
	}
	var challenge []byte
	var done bool
	var saslErr error
	if hasIR {
		challenge, done, saslErr = saslSrv.Next(response)
	} else {
		challenge, done, saslErr = saslSrv.Next(nil)
	}
	for {
		if saslErr != nil {
			return cs.sendAuthError(saslErr)
		}
		if done {
			return cs.writeReply(235, EnhancedCode{2, 7, 0}, "Authentication successful")
		}
		if err := cs.writeRaw("334 " + base64.StdEncoding.EncodeToString(challenge)); err != nil {
			return err
		}
		line, tooLong, err := cs.readLine(cs.srv.lineLimit())
		if err != nil {
			return err
		}
		if tooLong {
			return cs.writeReply(500, EnhancedCode{5, 5, 2}, "Line too long")
		}
		line = trimLineEnding(line)
		if line == "*" {
			return cs.writeReply(501, EnhancedCode{5, 7, 0}, "Authentication cancelled")
		}
		if line == "=" {
			response = []byte{}
		} else {
			decoded, derr := base64.StdEncoding.DecodeString(line)
			if derr != nil {
				return cs.writeReply(501, EnhancedCode{5, 5, 2}, "Invalid base64 AUTH response")
			}
			response = decoded
		}
		challenge, done, saslErr = saslSrv.Next(response)
	}
}

func (cs *connState) sendAuthError(err error) error {
	switch {
	case errors.Is(err, sasl.ErrInvalidResponse):
		return cs.writeReply(501, EnhancedCode{5, 5, 2}, "Invalid authentication response")
	case errors.Is(err, ErrAuthFailed), errors.Is(err, sasl.ErrAuthFailed):
		return cs.writeReply(535, EnhancedCode{5, 7, 8}, "Authentication credentials invalid")
	default:
		return cs.writeReply(454, EnhancedCode{4, 7, 0}, "Temporary authentication failure")
	}
}

func mailSizeParam(arg string) (size int64, present, valid bool) {
	rest := arg
	if i := strings.IndexByte(arg, '>'); i >= 0 {
		rest = arg[i+1:]
	} else if i := strings.IndexAny(arg, " \t"); i >= 0 {
		rest = arg[i+1:]
	} else {
		rest = ""
	}
	for _, field := range strings.Fields(rest) {
		if len(field) >= 5 && strings.EqualFold(field[:5], "SIZE=") {
			n, err := strconv.ParseInt(field[5:], 10, 64)
			if err != nil || n < 0 {
				return 0, true, false
			}
			return n, true, true
		}
	}
	return 0, false, false
}

func extractPath(arg, keyword string) (string, bool) {
	s := strings.TrimSpace(arg)
	if len(s) < len(keyword) || !strings.EqualFold(s[:len(keyword)], keyword) {
		return "", false
	}
	rest := strings.TrimSpace(s[len(keyword):])
	if strings.HasPrefix(rest, "<") {
		end := strings.IndexByte(rest, '>')
		if end < 0 {
			return "", false
		}
		return rest[1:end], true
	}
	if i := strings.IndexAny(rest, " \t"); i >= 0 {
		rest = rest[:i]
	}
	return rest, true
}

func (cs *connState) handleMail(arg string) error {
	if !cs.greeted {
		return cs.writeReply(503, EnhancedCode{5, 5, 1}, "Send EHLO or HELO first")
	}
	addr, ok := extractPath(arg, "FROM:")
	if !ok {
		return cs.writeReply(501, EnhancedCode{5, 5, 4}, "MAIL syntax error; expected FROM:<address>")
	}
	if size, present, valid := mailSizeParam(arg); present {
		if !valid {
			return cs.writeReply(501, EnhancedCode{5, 5, 4}, "Invalid SIZE parameter")
		}
		if size > cs.srv.maxMessage() {
			return cs.writeReply(552, EnhancedCode{5, 3, 4}, "Message size exceeds fixed maximum message size")
		}
	}
	cs.resetTransaction()
	if cs.session == nil {
		return cs.writeReply(451, EnhancedCode{4, 3, 0}, "Temporary local problem; try again later")
	}
	if err := cs.session.Mail(addr, &MailOptions{}); err != nil {
		return cs.sendErrorReply(err)
	}
	cs.inMail = true
	cs.rcptCount = 0
	return cs.writeReply(250, EnhancedCode{2, 1, 0}, "OK")
}

func (cs *connState) handleRcpt(arg string) error {
	if !cs.greeted {
		return cs.writeReply(503, EnhancedCode{5, 5, 1}, "Send EHLO or HELO first")
	}
	if !cs.inMail || cs.session == nil {
		return cs.writeReply(503, EnhancedCode{5, 5, 1}, "Need MAIL command first")
	}
	addr, ok := extractPath(arg, "TO:")
	if !ok {
		return cs.writeReply(501, EnhancedCode{5, 5, 4}, "RCPT syntax error; expected TO:<address>")
	}
	if cs.srv.MaxRecipients > 0 && cs.rcptCount >= cs.srv.MaxRecipients {
		return cs.writeReply(452, EnhancedCode{4, 5, 3}, "Too many recipients")
	}
	if err := cs.session.Rcpt(addr, &RcptOptions{}); err != nil {
		return cs.sendErrorReply(err)
	}
	cs.rcptCount++
	return cs.writeReply(250, EnhancedCode{2, 1, 5}, "OK")
}

func (cs *connState) handleData() error {
	if !cs.greeted {
		return cs.writeReply(503, EnhancedCode{5, 5, 1}, "Send EHLO or HELO first")
	}
	if !cs.inMail || cs.rcptCount == 0 || cs.session == nil {
		return cs.writeReply(503, EnhancedCode{5, 5, 1}, "Need RCPT command first")
	}
	if err := cs.writeReply(354, EnhancedCode{}, "End data with <CR><LF>.<CR><LF>"); err != nil {
		return err
	}
	maxMsg := cs.srv.maxMessage()
	lineLimit := int(maxMsg) + 2
	if lineLimit < 1024 {
		lineLimit = 1024
	}
	var body bytes.Buffer
	tooLarge := false
	prevCRLF := true
	for {
		line, tooLong, endsCRLF, err := readLineLimitedCRLF(cs, cs.br, lineLimit)
		if err != nil {
			return err
		}
		if tooLong {
			tooLarge = true
			prevCRLF = endsCRLF
			continue
		}
		// Strict RFC 5321 DATA termination: only <CR><LF>.<CR><LF> (or a
		// leading .<CR><LF>) ends DATA. Bare LF sequences must not trigger
		// EOD (prevents SMTP smuggling, CVE-2023-51764 class).
		if prevCRLF && line == ".\r\n" {
			break
		}
		if prevCRLF && strings.HasPrefix(line, "..") {
			line = line[1:]
		}
		prevCRLF = endsCRLF
		if !tooLarge {
			if int64(body.Len()+len(line)) > maxMsg {
				tooLarge = true
			} else {
				body.WriteString(line)
			}
		}
	}
	if tooLarge {
		cs.resetTransaction()
		return cs.writeReply(552, EnhancedCode{5, 3, 4}, "Message size exceeds fixed maximum message size")
	}
	err := cs.session.Data(bytes.NewReader(body.Bytes()))
	if err != nil {
		cs.resetTransaction()
		return cs.sendErrorReply(err)
	}
	cs.resetTransaction()
	return cs.writeReply(250, EnhancedCode{2, 0, 0}, "OK")
}

func (cs *connState) sendErrorReply(err error) error {
	var se *SMTPError
	if errors.As(err, &se) {
		code := se.Code
		if code == 0 {
			code = 451
		}
		msg := se.Message
		if msg == "" {
			msg = "Error"
		}
		return cs.writeReply(code, se.EnhancedCode, msg)
	}
	switch {
	case errors.Is(err, ErrAuthFailed):
		return cs.writeReply(535, EnhancedCode{5, 7, 8}, "Authentication credentials invalid")
	case errors.Is(err, ErrAuthRequired):
		return cs.writeReply(530, EnhancedCode{5, 7, 0}, "Authentication required")
	case errors.Is(err, ErrDataTooLarge):
		return cs.writeReply(552, EnhancedCode{5, 3, 4}, "Message size exceeds fixed maximum message size")
	case errors.Is(err, ErrTooManyRecipients):
		return cs.writeReply(452, EnhancedCode{4, 5, 3}, "Too many recipients")
	default:
		return cs.writeReply(451, EnhancedCode{4, 3, 0}, "Temporary local problem; try again later")
	}
}
