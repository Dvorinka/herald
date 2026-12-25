package imap

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/egress"
	"github.com/Dvorinka/herald/internal/inbound"
	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func rawMessage(subject, messageID string, extraHeaders ...string) []byte {
	var b strings.Builder
	b.WriteString("From: sender@example.com\r\n")
	for _, h := range extraHeaders {
		b.WriteString(h + "\r\n")
	}
	b.WriteString("Subject: " + subject + "\r\n")
	b.WriteString("Message-ID: <" + messageID + ">\r\n")
	b.WriteString("\r\nbody of " + subject + "\r\n")
	return []byte(b.String())
}

// fakeServer is a minimal real-protocol IMAP server on a loopback
// listener: greeting, LOGIN, AUTHENTICATE XOAUTH2, CAPABILITY,
// SELECT INBOX, UID SEARCH UNSEEN, UID FETCH (BODY.PEEK[]),
// UID STORE +FLAGS (\Seen), IDLE/DONE, LOGOUT.
type fakeServer struct {
	t  *testing.T
	ln net.Listener

	mu       sync.Mutex
	msgs     map[uint32][]byte
	seen     map[uint32]bool
	flagged  []uint32
	username string
	password string

	// expectAccessToken, when set, is the token the XOAUTH2 payload
	// must carry; decoded payloads are recorded in saslPayloads.
	expectAccessToken string
	saslPayloads      []string

	// idleDelay/idleUID/idleRaw: after this delay inside IDLE the
	// server adds the message and sends an untagged EXISTS.
	idleDelay time.Duration
	idleUID   uint32
	idleRaw   []byte
	idleCount int

	wg sync.WaitGroup
}

func newFakeServer(t *testing.T, username, password string) *fakeServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &fakeServer{t: t, ln: ln, msgs: map[uint32][]byte{}, seen: map[uint32]bool{},
		username: username, password: password}
	s.wg.Add(1)
	go s.serve()
	t.Cleanup(func() {
		ln.Close()
		s.wg.Wait()
	})
	return s
}

func (s *fakeServer) port() int {
	return s.ln.Addr().(*net.TCPAddr).Port
}

func (s *fakeServer) serve() {
	defer s.wg.Done()
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.handle(conn)
		}()
	}
}

func (s *fakeServer) handle(conn net.Conn) {
	defer conn.Close()
	r := bufio.NewReader(conn)
	fmt.Fprint(conn, "* OK fake IMAP ready\r\n")
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		tag, rest, found := strings.Cut(line, " ")
		if !found {
			fmt.Fprintf(conn, "* BAD malformed\r\n")
			continue
		}
		switch {
		case rest == "LOGOUT":
			fmt.Fprintf(conn, "* BYE bye\r\n%s OK LOGOUT done\r\n", tag)
			return
		case rest == "CAPABILITY":
			fmt.Fprintf(conn, "* CAPABILITY IMAP4rev1 IDLE XOAUTH2 UIDPLUS\r\n%s OK CAPABILITY done\r\n", tag)
		case strings.HasPrefix(rest, "AUTHENTICATE XOAUTH2 "):
			encoded := strings.TrimPrefix(rest, "AUTHENTICATE XOAUTH2 ")
			decoded, derr := base64.StdEncoding.DecodeString(encoded)
			s.mu.Lock()
			s.saslPayloads = append(s.saslPayloads, string(decoded))
			s.mu.Unlock()
			want := "user=" + s.username + "\x01auth=Bearer " + s.expectAccessToken + "\x01\x01"
			if derr == nil && s.expectAccessToken != "" && string(decoded) == want {
				fmt.Fprintf(conn, "%s OK AUTHENTICATE done\r\n", tag)
			} else {
				fmt.Fprintf(conn, "%s NO invalid XOAUTH2 payload\r\n", tag)
			}
		case rest == "IDLE":
			s.mu.Lock()
			s.idleCount++
			s.mu.Unlock()
			fmt.Fprintf(conn, "+ idling\r\n")
			if s.idleDelay > 0 {
				go func() {
					time.Sleep(s.idleDelay)
					s.mu.Lock()
					s.msgs[s.idleUID] = s.idleRaw
					n := len(s.msgs)
					s.mu.Unlock()
					fmt.Fprintf(conn, "* %d EXISTS\r\n", n)
				}()
			}
			// Read until the client leaves IDLE with DONE.
			for {
				doneLine, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if strings.TrimRight(doneLine, "\r\n") == "DONE" {
					break
				}
			}
			fmt.Fprintf(conn, "%s OK IDLE done\r\n", tag)
		case strings.HasPrefix(rest, "LOGIN "):
			if strings.Contains(rest, strconv.Quote(s.username)) && strings.Contains(rest, strconv.Quote(s.password)) {
				fmt.Fprintf(conn, "%s OK LOGIN done\r\n", tag)
			} else {
				fmt.Fprintf(conn, "%s NO invalid credentials\r\n", tag)
			}
		case rest == "SELECT INBOX":
			s.mu.Lock()
			n := len(s.msgs)
			s.mu.Unlock()
			fmt.Fprintf(conn, "* %d EXISTS\r\n* OK [UIDVALIDITY 77] UIDs valid\r\n%s OK [READ-WRITE] SELECT done\r\n", n, tag)
		case rest == "UID SEARCH UNSEEN":
			s.mu.Lock()
			var uids []uint32
			for uid := range s.msgs {
				if !s.seen[uid] {
					uids = append(uids, uid)
				}
			}
			s.mu.Unlock()
			sort.Slice(uids, func(i, j int) bool { return uids[i] < uids[j] })
			parts := make([]string, len(uids))
			for i, uid := range uids {
				parts[i] = strconv.FormatUint(uint64(uid), 10)
			}
			fmt.Fprintf(conn, "* SEARCH %s\r\n%s OK SEARCH done\r\n", strings.Join(parts, " "), tag)
		case strings.HasPrefix(rest, "UID FETCH "):
			fields := strings.Fields(rest)
			uid, _ := strconv.ParseUint(fields[2], 10, 32)
			s.mu.Lock()
			raw, ok := s.msgs[uint32(uid)]
			s.mu.Unlock()
			if !ok {
				fmt.Fprintf(conn, "%s NO no such message\r\n", tag)
				continue
			}
			fmt.Fprintf(conn, "* 1 FETCH (UID %d BODY[] {%d}\r\n", uid, len(raw))
			conn.Write(raw)
			fmt.Fprintf(conn, ")\r\n%s OK FETCH done\r\n", tag)
		case strings.HasPrefix(rest, "UID STORE "):
			fields := strings.Fields(rest)
			uid, _ := strconv.ParseUint(fields[2], 10, 32)
			s.mu.Lock()
			s.seen[uint32(uid)] = true
			s.flagged = append(s.flagged, uint32(uid))
			s.mu.Unlock()
			fmt.Fprintf(conn, "%s OK STORE done\r\n", tag)
		default:
			fmt.Fprintf(conn, "%s BAD unsupported command\r\n", tag)
		}
	}
}

func (s *fakeServer) flaggedUIDs() []uint32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]uint32(nil), s.flagged...)
}

func (s *fakeServer) isSeen(uid uint32) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.seen[uid]
}

func (s *fakeServer) xoauthPayloads() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.saslPayloads...)
}

func (s *fakeServer) idleCountValue() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.idleCount
}

// setupSource builds a project plus one enabled imap source pointing
// at srv (or at the fake session's implied host when srv is nil).
func setupSource(t *testing.T, st *store.Store, key secret.Key, host string, port int, username, password string) (string, store.InboundSource) {
	t.Helper()
	ctx := context.Background()
	project, _, _, err := st.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	creds := store.InboundSourceCredentials{Password: password}
	plain, err := creds.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := secret.Seal(key, plain)
	if err != nil {
		t.Fatal(err)
	}
	src, err := st.CreateInboundSource(ctx, store.InboundSource{
		ProjectID: project.ID, Name: "mailbox", Type: store.InboundSourceIMAP, Enabled: true,
		Host: &host, Port: &port, Username: &username, CredentialsEncrypted: sealed,
	}, store.EventActor{})
	if err != nil {
		t.Fatal(err)
	}
	return project.ID, src
}

func countInbound(t *testing.T, st *store.Store, projectID string) []store.InboundMessage {
	t.Helper()
	msgs, _, err := st.ListInbound(context.Background(), projectID, store.InboundFilter{})
	if err != nil {
		t.Fatal(err)
	}
	return msgs
}

func testKey() secret.Key {
	var k secret.Key
	for i := range k {
		k[i] = byte(i + 1)
	}
	return k
}

func TestPollRealServerIngestsUnseenFlagsAndSkipsSeen(t *testing.T) {
	pool := testdb.New(t)
	st := store.New(pool)
	key := testKey()
	srv := newFakeServer(t, "support@example.com", "app-password")
	srv.msgs[11] = rawMessage("one", "one@example.com", "To: rcpt@example.com")
	srv.msgs[12] = rawMessage("already read", "read@example.com", "To: rcpt@example.com")
	srv.seen[12] = true
	srv.msgs[14] = rawMessage("two", "two@example.com", "Delivered-To: original@example.com", "To: rcpt@example.com")

	projectID, _ := setupSource(t, st, key, "127.0.0.1", srv.port(), "support@example.com", "app-password")
	p := New(st, key, slog.New(slog.NewTextHandler(io.Discard, nil)))
	p.AllowLoopbackPlaintext = true

	stats, err := p.PollOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if stats.Ingested != 2 || stats.Duplicates != 0 || stats.Failed != 0 {
		t.Fatalf("stats = %+v, want 2 ingested", stats)
	}
	msgs := countInbound(t, st, projectID)
	if len(msgs) != 2 {
		t.Fatalf("stored %d messages, want 2: %+v", len(msgs), msgs)
	}
	// Envelope: uid 14 must use Delivered-To, not the visible To.
	var sawDelivered bool
	for _, m := range msgs {
		for _, r := range m.EnvelopeRecipients {
			if r == "original@example.com" {
				sawDelivered = true
			}
		}
		raw, err := st.GetInboundRaw(context.Background(), projectID, m.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), "Subject:") {
			t.Fatalf("raw round trip broken: %q", raw)
		}
	}
	if !sawDelivered {
		t.Fatalf("Delivered-To recipient not used: %+v", msgs)
	}
	flagged := srv.flaggedUIDs()
	if len(flagged) != 2 || flagged[0] != 11 || flagged[1] != 14 {
		t.Fatalf("flagged = %v, want [11 14]", flagged)
	}
	if !srv.isSeen(11) || !srv.isSeen(14) || !srv.isSeen(12) {
		t.Fatalf("seen state wrong: 11=%v 12=%v 14=%v", srv.isSeen(11), srv.isSeen(12), srv.isSeen(14))
	}

	// Cursor records UIDVALIDITY:lastUID.
	srcs, err := st.ListEnabledInboundSourcesByType(context.Background(), store.InboundSourceIMAP)
	if err != nil || len(srcs) != 1 || srcs[0].Cursor != "77:14" {
		t.Fatalf("cursor: %+v err=%v", srcs, err)
	}
	if srcs[0].LastUsedAt == nil {
		t.Fatalf("last_used_at not touched")
	}

	// Second poll: everything is seen now, nothing new is stored.
	stats, err = p.PollOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if stats.Ingested != 0 || stats.Duplicates != 0 {
		t.Fatalf("second poll stats = %+v, want quiet", stats)
	}
	if msgs := countInbound(t, st, projectID); len(msgs) != 2 {
		t.Fatalf("after second poll stored %d, want 2", len(msgs))
	}
}

func TestPollDuplicateFlagsWithoutDoubleIngest(t *testing.T) {
	pool := testdb.New(t)
	st := store.New(pool)
	key := testKey()
	srv := newFakeServer(t, "support@example.com", "app-password")
	raw := rawMessage("dup", "dup@example.com", "To: rcpt@example.com")
	srv.msgs[21] = raw

	projectID, _ := setupSource(t, st, key, "127.0.0.1", srv.port(), "support@example.com", "app-password")
	// The same bytes arrived earlier through another transport.
	if _, _, err := inbound.Accept(context.Background(), st, projectID, "push", []string{"rcpt@example.com"}, raw); err != nil {
		t.Fatal(err)
	}

	p := New(st, key, slog.New(slog.NewTextHandler(io.Discard, nil)))
	p.AllowLoopbackPlaintext = true
	stats, err := p.PollOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if stats.Duplicates != 1 || stats.Ingested != 0 {
		t.Fatalf("stats = %+v, want 1 duplicate", stats)
	}
	if flagged := srv.flaggedUIDs(); len(flagged) != 1 || flagged[0] != 21 {
		t.Fatalf("flagged = %v, want [21] (duplicate must still be acked)", flagged)
	}
	if msgs := countInbound(t, st, projectID); len(msgs) != 1 {
		t.Fatalf("stored %d messages, want 1 (no double ingest)", len(msgs))
	}
}

func TestPollBadCredentialsLogsAndSkips(t *testing.T) {
	pool := testdb.New(t)
	st := store.New(pool)
	key := testKey()
	srv := newFakeServer(t, "support@example.com", "correct-password")
	srv.msgs[31] = rawMessage("secret", "secret@example.com", "To: rcpt@example.com")

	projectID, _ := setupSource(t, st, key, "127.0.0.1", srv.port(), "support@example.com", "wrong-password")
	p := New(st, key, slog.New(slog.NewTextHandler(io.Discard, nil)))
	p.AllowLoopbackPlaintext = true

	stats, err := p.PollOnce(context.Background())
	if err != nil {
		t.Fatalf("bad credentials must not fail the poll: %v", err)
	}
	if stats.Skipped != 1 || stats.Ingested != 0 {
		t.Fatalf("stats = %+v, want 1 skipped source", stats)
	}
	if flagged := srv.flaggedUIDs(); len(flagged) != 0 {
		t.Fatalf("flagged = %v, want none", flagged)
	}
	if msgs := countInbound(t, st, projectID); len(msgs) != 0 {
		t.Fatalf("stored %d messages on bad credentials, want 0", len(msgs))
	}
}

// fakeSession is the in-memory Session for poll-logic tests that do
// not need the wire.
type fakeSession struct {
	msgs        map[uint32][]byte
	unseen      []uint32
	flagged     []uint32
	moved       map[uint32]string
	deleted     []uint32
	failMark    bool
	uidValidity uint32
}

func (f *fakeSession) UnseenUIDs(context.Context) ([]uint32, error) {
	return append([]uint32(nil), f.unseen...), nil
}
func (f *fakeSession) Fetch(_ context.Context, uid uint32) ([]byte, error) {
	raw, ok := f.msgs[uid]
	if !ok {
		return nil, fmt.Errorf("no uid %d", uid)
	}
	return raw, nil
}
func (f *fakeSession) MarkSeen(_ context.Context, uid uint32) error {
	if f.failMark {
		return fmt.Errorf("store refused")
	}
	f.flagged = append(f.flagged, uid)
	return nil
}
func (f *fakeSession) Move(_ context.Context, uid uint32, folder string) error {
	if f.moved == nil {
		f.moved = map[uint32]string{}
	}
	f.moved[uid] = folder
	return nil
}
func (f *fakeSession) Delete(_ context.Context, uid uint32) error {
	f.deleted = append(f.deleted, uid)
	return nil
}
func (f *fakeSession) UIDValidity() uint32 { return f.uidValidity }
func (f *fakeSession) SupportsIDLE() bool  { return false }
func (f *fakeSession) Idle(context.Context, time.Duration) (bool, error) {
	return false, nil
}
func (f *fakeSession) Close() error { return nil }

func TestPollMarkFailureRetriesAndDedupes(t *testing.T) {
	pool := testdb.New(t)
	st := store.New(pool)
	key := testKey()
	raw := rawMessage("retry", "retry@example.com", "To: rcpt@example.com")
	sess := &fakeSession{msgs: map[uint32][]byte{41: raw}, unseen: []uint32{41}, failMark: true, uidValidity: 9}

	projectID, _ := setupSource(t, st, key, "imap.example.com", 993, "support@example.com", "pw")
	p := New(st, key, slog.New(slog.NewTextHandler(io.Discard, nil)))
	p.DialFunc = func(context.Context, Config) (Session, error) { return sess, nil }

	stats, err := p.PollOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if stats.Failed != 1 || stats.Ingested != 0 {
		t.Fatalf("stats = %+v, want 1 failed flag, nothing counted ingested", stats)
	}
	if msgs := countInbound(t, st, projectID); len(msgs) != 1 {
		t.Fatalf("message must be stored before the flag attempt: %d stored", len(msgs))
	}
	if len(sess.flagged) != 0 {
		t.Fatalf("flagged = %v despite STORE failure", sess.flagged)
	}

	// Next poll: still unseen on the server, dedupe finds the stored
	// row, and the flag now lands.
	sess.failMark = false
	stats, err = p.PollOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if stats.Duplicates != 1 {
		t.Fatalf("stats = %+v, want 1 duplicate on retry", stats)
	}
	if len(sess.flagged) != 1 || sess.flagged[0] != 41 {
		t.Fatalf("flagged = %v, want [41]", sess.flagged)
	}
	if msgs := countInbound(t, st, projectID); len(msgs) != 1 {
		t.Fatalf("stored %d after retry, want 1", len(msgs))
	}
}

func TestPollNoRecipientDerivationLeavesUnseen(t *testing.T) {
	pool := testdb.New(t)
	st := store.New(pool)
	key := testKey()
	// No To/Delivered-To/X-Original-To, and the sign-in name is not an
	// email address: nothing honest to store as envelope recipients.
	raw := []byte("From: sender@example.com\r\nSubject: orphan\r\nMessage-ID: <orphan@example.com>\r\n\r\nbody\r\n")
	sess := &fakeSession{msgs: map[uint32][]byte{51: raw}, unseen: []uint32{51}, uidValidity: 9}
	projectID, _ := setupSource(t, st, key, "imap.example.com", 993, "support", "pw")
	p := New(st, key, slog.New(slog.NewTextHandler(io.Discard, nil)))
	p.DialFunc = func(context.Context, Config) (Session, error) { return sess, nil }

	stats, err := p.PollOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if stats.Failed != 1 || len(sess.flagged) != 0 {
		t.Fatalf("stats = %+v flagged=%v, want failure and no flag", stats, sess.flagged)
	}
	if msgs := countInbound(t, st, projectID); len(msgs) != 0 {
		t.Fatalf("stored %d orphan messages, want 0", len(msgs))
	}
}

func TestRecipientsFor(t *testing.T) {
	cases := []struct {
		name string
		raw  []byte
		user string
		want []string
	}{
		{"delivered-to wins", rawMessage("s", "a@x", "Delivered-To: orig@example.com", "To: visible@example.com"), "support@example.com", []string{"orig@example.com"}},
		{"x-original-to wins over to", rawMessage("s", "a@x", "X-Original-To: orig@example.com", "To: visible@example.com"), "support@example.com", []string{"orig@example.com"}},
		{"to fallback", rawMessage("s", "a@x", "To: Visible <visible@example.com>"), "support@example.com", []string{"visible@example.com"}},
		{"username fallback", []byte("From: a@b.example\r\nSubject: s\r\n\r\nbody\r\n"), "support@example.com", []string{"support@example.com"}},
		{"no derivation", []byte("From: a@b.example\r\nSubject: s\r\n\r\nbody\r\n"), "support", nil},
		{"dedupe case-insensitive", rawMessage("s", "a@x", "Delivered-To: Orig@Example.com", "X-Original-To: orig@example.com", "To: orig@example.com"), "support@example.com", []string{"Orig@Example.com"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := RecipientsFor(c.raw, c.user)
			if len(got) != len(c.want) {
				t.Fatalf("got %v want %v", got, c.want)
			}
			for i := range got {
				if got[i] != c.want[i] {
					t.Fatalf("got %v want %v", got, c.want)
				}
			}
		})
	}
}

func TestPlaintextOnlyForExplicitLoopback(t *testing.T) {
	if !(Config{Host: "127.0.0.1", AllowLoopbackPlaintext: true}).usePlaintext() {
		t.Fatalf("loopback IP with the flag must allow plaintext")
	}
	if !(Config{Host: "localhost", AllowLoopbackPlaintext: true}).usePlaintext() {
		t.Fatalf("localhost with the flag must allow plaintext")
	}
	if (Config{Host: "imap.example.com", AllowLoopbackPlaintext: true}).usePlaintext() {
		t.Fatalf("plaintext must never be allowed off-loopback")
	}
	if (Config{Host: "127.0.0.1"}).usePlaintext() {
		t.Fatalf("loopback without the flag must still use TLS")
	}
	if _, err := Dial(context.Background(), Config{Host: "127.0.0.1", Username: "u"}); err == nil {
		t.Fatalf("Dial without a password or access token must fail before connecting")
	}
}

// setupOAuthSource is setupSource for a source carrying OAuth2
// credentials instead of a mailbox password.
func setupOAuthSource(t *testing.T, st *store.Store, key secret.Key, host string, port int, username string, creds store.InboundSourceCredentials) (string, store.InboundSource) {
	t.Helper()
	ctx := context.Background()
	project, _, _, err := st.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	plain, err := creds.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := secret.Seal(key, plain)
	if err != nil {
		t.Fatal(err)
	}
	src, err := st.CreateInboundSource(ctx, store.InboundSource{
		ProjectID: project.ID, Name: "mailbox", Type: store.InboundSourceIMAP, Enabled: true,
		Host: &host, Port: &port, Username: &username, CredentialsEncrypted: sealed,
	}, store.EventActor{})
	if err != nil {
		t.Fatal(err)
	}
	return project.ID, src
}

func TestPollOAuth2XOAUTH2IngestsAndPersistsRotatedRefresh(t *testing.T) {
	pool := testdb.New(t)
	st := store.New(pool)
	key := testKey()
	srv := newFakeServer(t, "support@example.com", "")
	srv.expectAccessToken = "ya29.fake-token"
	srv.msgs[71] = rawMessage("oauth", "oauth@example.com", "To: rcpt@example.com")

	var tokenForm url.Values
	tokenScope := ""
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Errorf("token form: %v", err)
		}
		tokenForm = r.Form
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  "ya29.fake-token",
			"refresh_token": "rotated-refresh",
			"expires_in":    3600,
			"token_type":    "Bearer",
		})
	}))
	t.Cleanup(tokenSrv.Close)

	projectID, _ := setupOAuthSource(t, st, key, "127.0.0.1", srv.port(), "support@example.com", store.InboundSourceCredentials{
		OAuthClientID: "cid", OAuthClientSecret: "csecret", OAuthRefreshToken: "old-refresh", OAuthProvider: "google",
	})
	p := New(st, key, slog.New(slog.NewTextHandler(io.Discard, nil)))
	p.AllowLoopbackPlaintext = true
	p.HTTPClient = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		tokenScope = egress.ScopeFromContext(req.Context())
		return tokenSrv.Client().Transport.RoundTrip(req)
	})}
	p.OAuthTokenURL = tokenSrv.URL

	stats, err := p.PollOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if stats.Ingested != 1 || stats.Skipped != 0 {
		t.Fatalf("stats = %+v, want 1 ingested via XOAUTH2", stats)
	}
	if tokenScope != projectID {
		t.Fatalf("token request egress scope = %q, want project %q", tokenScope, projectID)
	}
	if tokenForm["grant_type"] == nil || tokenForm.Get("grant_type") != "refresh_token" ||
		tokenForm.Get("refresh_token") != "old-refresh" || tokenForm.Get("client_id") != "cid" || tokenForm.Get("client_secret") != "csecret" {
		t.Fatalf("token exchange form = %v", tokenForm)
	}
	payloads := srv.xoauthPayloads()
	want := "user=support@example.com\x01auth=Bearer ya29.fake-token\x01\x01"
	if len(payloads) != 1 || payloads[0] != want {
		t.Fatalf("XOAUTH2 payloads = %q, want %q", payloads, want)
	}
	if flagged := srv.flaggedUIDs(); len(flagged) != 1 || flagged[0] != 71 {
		t.Fatalf("flagged = %v, want [71]", flagged)
	}
	if msgs := countInbound(t, st, projectID); len(msgs) != 1 {
		t.Fatalf("stored %d messages, want 1", len(msgs))
	}
	// The rotated refresh token must be persisted (sealed) for the next sign-in.
	srcs, err := st.ListEnabledInboundSourcesByType(context.Background(), store.InboundSourceIMAP)
	if err != nil || len(srcs) != 1 {
		t.Fatalf("list sources: %+v err=%v", srcs, err)
	}
	plain, err := secret.Open(key, srcs[0].CredentialsEncrypted)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := store.UnmarshalInboundSourceCredentials(plain)
	if err != nil {
		t.Fatal(err)
	}
	if stored.OAuthRefreshToken != "rotated-refresh" {
		t.Fatalf("persisted refresh token = %q, want the rotated one", stored.OAuthRefreshToken)
	}
}

func TestPollOAuth2TokenEndpointFailureLeavesUnseen(t *testing.T) {
	pool := testdb.New(t)
	st := store.New(pool)
	key := testKey()
	srv := newFakeServer(t, "support@example.com", "")
	srv.expectAccessToken = "ya29.fake-token"
	srv.msgs[81] = rawMessage("oauth-fail", "oauth-fail@example.com", "To: rcpt@example.com")

	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"error":"server_error"}`))
	}))
	t.Cleanup(tokenSrv.Close)

	projectID, _ := setupOAuthSource(t, st, key, "127.0.0.1", srv.port(), "support@example.com", store.InboundSourceCredentials{
		OAuthClientID: "cid", OAuthClientSecret: "csecret", OAuthRefreshToken: "old-refresh", OAuthProvider: "microsoft",
	})
	p := New(st, key, slog.New(slog.NewTextHandler(io.Discard, nil)))
	p.AllowLoopbackPlaintext = true
	p.HTTPClient = tokenSrv.Client()
	p.OAuthTokenURL = tokenSrv.URL

	stats, err := p.PollOnce(context.Background())
	if err != nil {
		t.Fatalf("token failure must skip the source, not fail the poll: %v", err)
	}
	if stats.Skipped != 1 || stats.Ingested != 0 {
		t.Fatalf("stats = %+v, want 1 skipped source", stats)
	}
	if srv.isSeen(81) || len(srv.flaggedUIDs()) != 0 {
		t.Fatalf("message must stay unseen on token failure")
	}
	if payloads := srv.xoauthPayloads(); len(payloads) != 0 {
		t.Fatalf("no XOAUTH2 attempt may happen without a token: %q", payloads)
	}
	if msgs := countInbound(t, st, projectID); len(msgs) != 0 {
		t.Fatalf("stored %d messages on token failure, want 0", len(msgs))
	}
}

func TestIDLEWakeupIngestsWithoutWaitingFullInterval(t *testing.T) {
	pool := testdb.New(t)
	st := store.New(pool)
	key := testKey()
	srv := newFakeServer(t, "support@example.com", "app-password")
	srv.idleDelay = 150 * time.Millisecond
	srv.idleUID = 91
	srv.idleRaw = rawMessage("idle", "idle@example.com", "To: rcpt@example.com")

	projectID, src := setupSource(t, st, key, "127.0.0.1", srv.port(), "support@example.com", "app-password")
	p := New(st, key, slog.New(slog.NewTextHandler(io.Discard, nil)))
	p.AllowLoopbackPlaintext = true
	p.Interval = 30 * time.Second // IDLE must wake long before this backstop

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		p.watchSource(ctx, src)
	}()

	start := time.Now()
	deadline := start.Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if msgs := countInbound(t, st, projectID); len(msgs) == 1 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	elapsed := time.Since(start)
	// The flag lands right after the store commits, in the same ingest
	// pass; cancelling before it would race the ack (the message would
	// be deduped and flagged by the next poll instead). Wait for the
	// ack itself, then cancel.
	flagDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(flagDeadline) && !srv.isSeen(91) {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("watcher did not stop on ctx cancellation")
	}
	if msgs := countInbound(t, st, projectID); len(msgs) != 1 {
		t.Fatalf("stored %d messages, want 1 ingested via IDLE wakeup", len(msgs))
	}
	if srv.idleCountValue() == 0 {
		t.Fatalf("server never saw an IDLE command")
	}
	if !srv.isSeen(91) {
		t.Fatalf("IDLE-woken message was not flagged \\Seen after storing")
	}
	t.Logf("IDLE wakeup ingested after %s (poll interval is %s)", elapsed, p.Interval)
}

func TestPollOnceConcurrentSourcesBounded(t *testing.T) {
	pool := testdb.New(t)
	st := store.New(pool)
	key := testKey()
	ctx := context.Background()
	project, _, _, err := st.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 4 {
		host, username := "imap.example.com", fmt.Sprintf("user%d@example.com", i)
		port := 993
		plain, err := store.InboundSourceCredentials{Password: "pw"}.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		sealed, err := secret.Seal(key, plain)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.CreateInboundSource(ctx, store.InboundSource{
			ProjectID: project.ID, Name: username, Type: store.InboundSourceIMAP, Enabled: true,
			Host: &host, Port: &port, Username: &username, CredentialsEncrypted: sealed,
		}, store.EventActor{}); err != nil {
			t.Fatal(err)
		}
	}
	var mu sync.Mutex
	inflight, maxSeen := 0, 0
	p := New(st, key, slog.New(slog.NewTextHandler(io.Discard, nil)))
	p.MaxConcurrentSources = 2
	p.DialFunc = func(context.Context, Config) (Session, error) {
		mu.Lock()
		inflight++
		if inflight > maxSeen {
			maxSeen = inflight
		}
		mu.Unlock()
		time.Sleep(250 * time.Millisecond)
		mu.Lock()
		inflight--
		mu.Unlock()
		return &fakeSession{uidValidity: 9}, nil
	}
	stats, err := p.PollOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Sources != 4 || stats.Skipped != 0 {
		t.Fatalf("stats = %+v, want 4 sources, none skipped", stats)
	}
	mu.Lock()
	defer mu.Unlock()
	if maxSeen != 2 {
		t.Fatalf("max concurrent dials = %d, want bound 2", maxSeen)
	}
	// No elapsed assertion: the maxSeen bound above is the
	// deterministic concurrency proof, and wall-clock bounds flake
	// on loaded CI runners (852ms observed against an 800ms bound).
}

// blockingIdleSession blocks in Idle until ctx is done, and records Close.
type blockingIdleSession struct {
	fakeSession
	closedCh  chan struct{}
	closeOnce sync.Once
	idleCh    chan struct{}
	idleOnce  sync.Once
}

func (s *blockingIdleSession) SupportsIDLE() bool { return true }
func (s *blockingIdleSession) Idle(ctx context.Context, _ time.Duration) (bool, error) {
	if s.idleCh != nil {
		s.idleOnce.Do(func() { close(s.idleCh) })
	}
	<-ctx.Done()
	return false, ctx.Err()
}
func (s *blockingIdleSession) Close() error {
	s.closeOnce.Do(func() { close(s.closedCh) })
	return nil
}

func TestTwoPollersOneLeaseOwner(t *testing.T) {
	pool := testdb.New(t)
	st := store.New(pool)
	key := testKey()
	raw := rawMessage("lease", "lease@example.com", "To: rcpt@example.com")
	sess := &fakeSession{msgs: map[uint32][]byte{61: raw}, unseen: []uint32{61}, uidValidity: 9}
	_, src := setupSource(t, st, key, "imap.example.com", 993, "support@example.com", "pw")

	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var dials atomic.Int32
	dial := func(ctx context.Context, cfg Config) (Session, error) {
		dials.Add(1)
		select {
		case entered <- struct{}{}:
		default:
		}
		select {
		case <-release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return sess, nil
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	p1 := New(st, key, log)
	p1.OwnerID, p1.LeaseTTL, p1.DialFunc = "replica-1", 30*time.Second, dial
	p2 := New(st, key, log)
	p2.OwnerID, p2.LeaseTTL, p2.DialFunc = "replica-2", 30*time.Second, dial

	ctx := context.Background()
	done1 := make(chan Stats, 1)
	go func() {
		s, _ := p1.PollOnce(ctx)
		done1 <- s
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("first poller never dialed")
	}
	// Second replica tries while the first holds the lease.
	s2, err := p2.PollOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if s2.Ingested != 0 || s2.Skipped != 1 {
		t.Fatalf("second poller stats = %+v, want skipped (lease held by replica-1)", s2)
	}
	close(release)
	s1 := <-done1
	if s1.Ingested != 1 {
		t.Fatalf("first poller stats = %+v, want 1 ingested", s1)
	}
	if dials.Load() != 1 {
		t.Fatalf("dials = %d, want exactly 1 active owner", dials.Load())
	}
	_ = src
}

func TestLeaseLossClosesWatcherSession(t *testing.T) {
	pool := testdb.New(t)
	st := store.New(pool)
	key := testKey()
	sess := &blockingIdleSession{fakeSession: fakeSession{uidValidity: 9}, closedCh: make(chan struct{}), idleCh: make(chan struct{})}
	_, src := setupSource(t, st, key, "imap.example.com", 993, "support@example.com", "pw")

	p := New(st, key, slog.New(slog.NewTextHandler(io.Discard, nil)))
	p.OwnerID = "replica-1"
	p.LeaseTTL = 300 * time.Millisecond
	p.DialFunc = func(context.Context, Config) (Session, error) { return sess, nil }

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		p.watchSource(ctx, src)
	}()
	// Wait until the watcher holds the lease and is idling.
	deadline := time.Now().Add(20 * time.Second)
	for {
		var owner *string
		err := pool.QueryRow(context.Background(), `SELECT lease_owner FROM inbound_sources WHERE id = $1`, src.ID).Scan(&owner)
		if err == nil && owner != nil && *owner == "replica-1" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("watcher never acquired the lease")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Wait until the watcher is actually idling on the dialed session: a
	// lease lost before that point never opens a session to close, so the
	// assertion below would race the watcher's startup under load.
	select {
	case <-sess.idleCh:
	case <-done:
		t.Fatal("watcher exited before idling")
	case <-time.After(20 * time.Second):
		t.Fatal("watcher never entered IDLE")
	}
	// Expire replica-1's lease and take it over as replica-2.
	if _, err := pool.Exec(context.Background(), `UPDATE inbound_sources SET lease_until = now() - interval '1 second' WHERE id = $1`, src.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := st.AcquireIMAPLease(context.Background(), src.ID, "replica-2", time.Minute); err != nil || !ok {
		t.Fatalf("takeover acquire ok=%v err=%v", ok, err)
	}
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("watcher did not step down after lease loss")
	}
	select {
	case <-sess.closedCh:
	default:
		t.Fatal("session was not closed on lease loss")
	}
}

func TestFencedRefreshTokenWrite(t *testing.T) {
	pool := testdb.New(t)
	st := store.New(pool)
	key := testKey()
	ctx := context.Background()
	_, src := setupSource(t, st, key, "imap.example.com", 993, "support@example.com", "pw")

	gen, ok, err := st.AcquireIMAPLease(ctx, src.ID, "owner-a", time.Minute)
	if err != nil || !ok {
		t.Fatalf("acquire ok=%v err=%v", ok, err)
	}
	// A competing replica cannot acquire while the lease is live.
	if _, ok, _ := st.AcquireIMAPLease(ctx, src.ID, "owner-b", time.Minute); ok {
		t.Fatal("second owner acquired a live lease")
	}
	fresh, err := st.GetInboundSource(ctx, src.ProjectID, src.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Concurrent credential edit bumps cred_version and fences us out.
	edited := fresh
	plain, _ := store.InboundSourceCredentials{Password: "edited-password"}.Marshal()
	sealedEdit, _ := secret.Seal(key, plain)
	edited.CredentialsEncrypted = sealedEdit
	if _, err := st.UpdateInboundSource(ctx, src.ProjectID, edited, store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	stale := []byte("stale-rotated-refresh")
	updated, err := st.UpdateIMAPRefreshTokenFenced(ctx, src.ID, "owner-a", gen, fresh.CredVersion, stale)
	if err != nil {
		t.Fatal(err)
	}
	if updated {
		t.Fatal("stale fenced write succeeded after credential edit")
	}
	after, _ := st.GetInboundSource(ctx, src.ProjectID, src.ID)
	if string(after.CredentialsEncrypted) == string(stale) {
		t.Fatal("stale rotation clobbered edited credentials")
	}
	// With the current cred_version the fenced write lands.
	updated, err = st.UpdateIMAPRefreshTokenFenced(ctx, src.ID, "owner-a", gen, after.CredVersion, stale)
	if err != nil || !updated {
		t.Fatalf("fenced write with current version: updated=%v err=%v", updated, err)
	}
	// Wrong lease generation is fenced out too.
	updated, _ = st.UpdateIMAPRefreshTokenFenced(ctx, src.ID, "owner-a", gen+99, after.CredVersion+1, stale)
	if updated {
		t.Fatal("wrong-generation fenced write succeeded")
	}
	// Renew/release honour generation.
	if ok, _ := st.RenewIMAPLease(ctx, src.ID, "owner-a", gen, time.Minute); !ok {
		t.Fatal("renew by holder failed")
	}
	if ok, _ := st.RenewIMAPLease(ctx, src.ID, "owner-a", gen+99, time.Minute); ok {
		t.Fatal("renew with wrong generation succeeded")
	}
	if err := st.ReleaseIMAPLease(ctx, src.ID, "owner-a", gen); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := st.AcquireIMAPLease(ctx, src.ID, "owner-b", time.Minute); err != nil || !ok {
		t.Fatalf("acquire after release ok=%v err=%v", ok, err)
	}
}

// A guarded dial to a peer that accepts TCP and then stalls the TLS
// handshake forever must fail at Config.Timeout, not hang on the
// caller's (here non-expiring) context.
func TestGuardedDialTLSHandshakeStallTimesOut(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				// Stall: never speak TLS (or anything else).
				_, _ = io.Copy(io.Discard, conn)
			}(conn)
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	guard, err := netguard.New("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err = Dial(context.Background(), Config{
		Host: "127.0.0.1", Port: port, Username: "u@example.com", Password: "pw",
		Timeout: 150 * time.Millisecond, Guard: guard, DisableGuard: false,
	})
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("dial to a TLS-stalling peer succeeded")
	}
	if elapsed >= time.Second {
		t.Fatalf("dial took %v, want a timeout well under 1s (err=%v)", elapsed, err)
	}
	if elapsed < 100*time.Millisecond {
		t.Fatalf("dial failed after %v, before the 150ms timeout could govern it (err=%v)", elapsed, err)
	}
	if !errors.Is(err, context.DeadlineExceeded) && !strings.Contains(strings.ToLower(err.Error()), "timeout") && !strings.Contains(strings.ToLower(err.Error()), "deadline") {
		t.Fatalf("dial error = %v, want a timeout/deadline error after %v", err, elapsed)
	}
}

// errIdleSession supports IDLE but fails the wait immediately, which
// sends the watcher into its reconnect backoff.
type errIdleSession struct {
	fakeSession
	idleCh   chan struct{}
	idleOnce sync.Once
}

func (s *errIdleSession) SupportsIDLE() bool { return true }
func (s *errIdleSession) Idle(context.Context, time.Duration) (bool, error) {
	s.idleOnce.Do(func() { close(s.idleCh) })
	return false, fmt.Errorf("idle wait failed (test)")
}

// A lease takeover during the watcher's reconnect backoff must make it
// step down before another OAuth2 exchange: the renewal loop now runs
// across backoff, and the loop top re-checks the lease generation
// before openSource touches the token endpoint again.
func TestWatcherStepsDownAfterLeaseTakeoverDuringReconnectBackoff(t *testing.T) {
	pool := testdb.New(t)
	st := store.New(pool)
	key := testKey()

	var exchanges atomic.Int32
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		exchanges.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "ya29.fake-token",
			"expires_in":   3600,
			"token_type":   "Bearer",
		})
	}))
	t.Cleanup(tokenSrv.Close)

	_, src := setupOAuthSource(t, st, key, "imap.example.com", 993, "support@example.com", store.InboundSourceCredentials{
		OAuthClientID: "cid", OAuthClientSecret: "csecret", OAuthRefreshToken: "old-refresh", OAuthProvider: "google",
	})
	sess := &errIdleSession{fakeSession: fakeSession{uidValidity: 9}, idleCh: make(chan struct{})}
	var dials atomic.Int32
	p := New(st, key, slog.New(slog.NewTextHandler(io.Discard, nil)))
	p.OwnerID = "replica-1"
	p.LeaseTTL = 30 * time.Second
	p.Interval = 600 * time.Millisecond // reconnect backoff after the IDLE failure
	p.HTTPClient = tokenSrv.Client()
	p.OAuthTokenURL = tokenSrv.URL
	p.DialFunc = func(context.Context, Config) (Session, error) {
		dials.Add(1)
		return sess, nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		p.watchSource(ctx, src)
	}()
	select {
	case <-sess.idleCh:
	case <-time.After(5 * time.Second):
		t.Fatal("watcher never reached its failing IDLE wait")
	}
	// The watcher is in reconnect backoff. Take its lease over.
	if _, err := pool.Exec(context.Background(), `UPDATE inbound_sources SET lease_until = now() - interval '1 second' WHERE id = $1`, src.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := st.AcquireIMAPLease(context.Background(), src.ID, "replica-2", time.Minute); err != nil || !ok {
		t.Fatalf("takeover acquire ok=%v err=%v", ok, err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		cancel()
		<-done
		t.Fatal("watcher did not step down after lease takeover during backoff")
	}
	if got := exchanges.Load(); got != 1 {
		t.Fatalf("OAuth2 exchanges = %d, want exactly 1 (no stale exchange after takeover)", got)
	}
	if got := dials.Load(); got != 1 {
		t.Fatalf("dials = %d, want exactly 1", got)
	}
}

func TestPollAckMoveAndDelete(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(c *store.InboundSourceCredentials)
		assert func(t *testing.T, sess *fakeSession)
	}{
		{
			name:   "move",
			mutate: func(c *store.InboundSourceCredentials) { c.MoveToFolder = "Archive" },
			assert: func(t *testing.T, sess *fakeSession) {
				if sess.moved[41] != "Archive" {
					t.Fatalf("moved = %v, want uid 41 -> Archive", sess.moved)
				}
				if len(sess.flagged) != 0 || len(sess.deleted) != 0 {
					t.Fatalf("flagged=%v deleted=%v, want neither on move", sess.flagged, sess.deleted)
				}
			},
		},
		{
			name:   "delete",
			mutate: func(c *store.InboundSourceCredentials) { c.DeleteAfter = true },
			assert: func(t *testing.T, sess *fakeSession) {
				if len(sess.deleted) != 1 || sess.deleted[0] != 41 {
					t.Fatalf("deleted = %v, want [41]", sess.deleted)
				}
				if len(sess.flagged) != 0 || len(sess.moved) != 0 {
					t.Fatalf("flagged=%v moved=%v, want neither on delete", sess.flagged, sess.moved)
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := testdb.New(t)
			st := store.New(pool)
			key := testKey()
			raw := rawMessage("ack-"+tc.name, "ack@example.com", "To: rcpt@example.com")
			sess := &fakeSession{msgs: map[uint32][]byte{41: raw}, unseen: []uint32{41}, uidValidity: 9}
			projectID, src := setupSource(t, st, key, "imap.example.com", 993, "support@example.com", "pw")
			creds := store.InboundSourceCredentials{Password: "pw"}
			tc.mutate(&creds)
			plain, err := creds.Marshal()
			if err != nil {
				t.Fatal(err)
			}
			sealed, err := secret.Seal(key, plain)
			if err != nil {
				t.Fatal(err)
			}
			if err := st.UpdateInboundSourceCredentials(context.Background(), src.ID, sealed); err != nil {
				t.Fatal(err)
			}
			p := New(st, key, slog.New(slog.NewTextHandler(io.Discard, nil)))
			p.DialFunc = func(context.Context, Config) (Session, error) { return sess, nil }
			stats, err := p.PollOnce(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if stats.Ingested != 1 || stats.Failed != 0 {
				t.Fatalf("stats = %+v, want 1 ingested 0 failed", stats)
			}
			if msgs := countInbound(t, st, projectID); len(msgs) != 1 {
				t.Fatalf("stored %d, want 1 (ack only after commit)", len(msgs))
			}
			tc.assert(t, sess)
		})
	}
}
