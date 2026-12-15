package submission

import (
	"bufio"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"net"
	"strings"
	"testing"
)

// readSMTPReply reads one (possibly multiline) SMTP reply and
// returns its code and full text.
func readSMTPReply(t *testing.T, r *bufio.Reader) (int, string) {
	t.Helper()
	var sb strings.Builder
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatalf("read reply: %v", err)
		}
		sb.WriteString(line)
		if len(line) < 4 || line[3] == ' ' {
			var code int
			if _, err := fmt.Sscanf(sb.String(), "%d", &code); err != nil {
				t.Fatalf("parse reply code from %q: %v", sb.String(), err)
			}
			return code, sb.String()
		}
	}
}

func smtpCmd(t *testing.T, c net.Conn, r *bufio.Reader, format string, args ...any) (int, string) {
	t.Helper()
	line := fmt.Sprintf(format, args...)
	if _, err := c.Write([]byte(line + "\r\n")); err != nil {
		t.Fatal(err)
	}
	return readSMTPReply(t, r)
}

// TestSubmissionAuthLogin drives AUTH LOGIN (both the prompted and
// initial-response forms) over STARTTLS with raw SMTP, then queues
// a message end-to-end. The username is ignored; the send-only key
// is the password, exactly as with PLAIN.
func TestSubmissionAuthLogin(t *testing.T) {
	f := start(t)

	// Prompted form: AUTH LOGIN, then username, then password.
	conn, err := net.Dial("tcp", f.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	r := bufio.NewReader(conn)
	if code, _ := readSMTPReply(t, r); code != 220 {
		t.Fatalf("greeting code=%d", code)
	}
	if code, resp := smtpCmd(t, conn, r, "EHLO localhost"); code != 250 {
		t.Fatalf("EHLO=%d %s", code, resp)
	}
	if code, _ := smtpCmd(t, conn, r, "STARTTLS"); code != 220 {
		t.Fatalf("STARTTLS=%d", code)
	}
	tconn := tls.Client(conn, &tls.Config{InsecureSkipVerify: true, ServerName: "localhost"}) //nolint:gosec // test fixture self-signed cert
	if err := tconn.Handshake(); err != nil {
		t.Fatal(err)
	}
	r = bufio.NewReader(tconn)
	if code, _ := smtpCmd(t, tconn, r, "EHLO localhost"); code != 250 {
		t.Fatalf("EHLO after TLS=%d", code)
	}
	if code, _ := smtpCmd(t, tconn, r, "AUTH LOGIN"); code != 334 {
		t.Fatalf("AUTH LOGIN=%d, want 334", code)
	}
	if code, _ := smtpCmd(t, tconn, r, "%s", base64.StdEncoding.EncodeToString([]byte("app"))); code != 334 {
		t.Fatalf("username step=%d, want 334", code)
	}
	if code, resp := smtpCmd(t, tconn, r, "%s", base64.StdEncoding.EncodeToString([]byte(f.sendKey))); code != 235 {
		t.Fatalf("password step=%d %s, want 235", code, resp)
	}
	if code, _ := smtpCmd(t, tconn, r, "MAIL FROM:<alice@example.com>"); code != 250 {
		t.Fatalf("MAIL FROM=%d", code)
	}
	if code, _ := smtpCmd(t, tconn, r, "RCPT TO:<bob@example.net>"); code != 250 {
		t.Fatalf("RCPT TO=%d", code)
	}
	if code, _ := smtpCmd(t, tconn, r, "DATA"); code != 354 {
		t.Fatalf("DATA=%d", code)
	}
	if _, err := tconn.Write([]byte(message + "\r\n.\r\n")); err != nil {
		t.Fatal(err)
	}
	if code, resp := readSMTPReply(t, r); code != 250 || !strings.Contains(resp, "queued as") {
		t.Fatalf("message=%d %s, want 250 queued", code, resp)
	}
	_ = tconn.Close()

	// Initial-response form with the admin key must still be refused
	// (send-only), and with the send key accepted on a fresh conn.
	conn2, err := net.Dial("tcp", f.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn2.Close()
	r2 := bufio.NewReader(conn2)
	_, _ = readSMTPReply(t, r2)
	if code, _ := smtpCmd(t, conn2, r2, "EHLO localhost"); code != 250 {
		t.Fatalf("EHLO=%d", code)
	}
	if code, _ := smtpCmd(t, conn2, r2, "STARTTLS"); code != 220 {
		t.Fatalf("STARTTLS=%d", code)
	}
	tconn2 := tls.Client(conn2, &tls.Config{InsecureSkipVerify: true, ServerName: "localhost"}) //nolint:gosec // test fixture self-signed cert
	if err := tconn2.Handshake(); err != nil {
		t.Fatal(err)
	}
	r2 = bufio.NewReader(tconn2)
	if code, _ := smtpCmd(t, tconn2, r2, "EHLO localhost"); code != 250 {
		t.Fatalf("EHLO after TLS=%d", code)
	}
	ir := base64.StdEncoding.EncodeToString([]byte("app"))
	if code, _ := smtpCmd(t, tconn2, r2, "AUTH LOGIN %s", ir); code != 334 {
		t.Fatalf("AUTH LOGIN with IR=%d, want 334 password prompt", code)
	}
	if code, _ := smtpCmd(t, tconn2, r2, "%s", base64.StdEncoding.EncodeToString([]byte(f.adminKey))); code != 535 {
		t.Fatalf("admin key password step=%d, want 535", code)
	}
}
