package imap

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/inbound"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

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
// listener: greeting, LOGIN, SELECT INBOX, UID SEARCH UNSEEN,
// UID FETCH (BODY.PEEK[]), UID STORE +FLAGS (\Seen), LOGOUT.
type fakeServer struct {
	t  *testing.T
	ln net.Listener

	mu       sync.Mutex
	msgs     map[uint32][]byte
	seen     map[uint32]bool
	flagged  []uint32
	username string
	password string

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
	})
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
func (f *fakeSession) UIDValidity() uint32 { return f.uidValidity }
func (f *fakeSession) Close() error        { return nil }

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
		t.Fatalf("Dial without a password must fail before connecting")
	}
}
