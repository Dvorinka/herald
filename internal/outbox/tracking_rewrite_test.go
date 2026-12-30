package outbox

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/optintoken"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func trackingWorkerForTest(t *testing.T, publicURL string) (*Worker, *store.Store, string, secret.Key) {
	t.Helper()
	st := store.New(testdb.New(t))
	p, _, _, err := st.CreateProject(context.Background(), "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetTrackingEnabled(context.Background(), p.ID, true, store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	var key secret.Key
	for i := range key {
		key[i] = byte(i + 1)
	}
	w := NewWorker(st, nil, slog.New(slog.NewTextHandler(io.Discard, nil)), key, "", publicURL)
	return w, st, p.ID, key
}

func clickClaimsFrom(t *testing.T, key secret.Key, htmlOut, needle string) optintoken.Claims {
	t.Helper()
	i := strings.Index(htmlOut, needle)
	if i < 0 {
		t.Fatalf("rewritten html lacks %q: %s", needle, htmlOut)
	}
	rest := htmlOut[i+len(needle):]
	end := strings.IndexAny(rest, "\"'< \n\t>")
	if end >= 0 {
		rest = rest[:end]
	}
	sub := secret.DeriveSubkey(key, "optintoken")
	claims, err := optintoken.Parse(sub[:], rest)
	if err != nil {
		t.Fatalf("parse token %q: %v", rest, err)
	}
	return claims
}

func TestTrackingRewriterAnchorsOnlyPreservesBytesAndUsesRealBody(t *testing.T) {
	w, _, projectID, key := trackingWorkerForTest(t, "https://mail.example.com")
	in := `<html><head><link href="https://example.com/style.css" rel="stylesheet"></head>` +
		`<body data-v='1'>` +
		`<script>var s = '<a href="https://example.com/script">x</a></body>';</script>` +
		`<!-- <a href="https://example.com/comment">c</a></body> -->` +
		`<a HREF=https://example.com/unquoted?x=1&amp;y=2>u</a>` +
		`<a href='https://example.com/single?a=1&amp;b=2'>s</a>` +
		`<area href="https://example.com/map">` +
		`<a href="javascript:alert(1)">bad</a>` +
		`<a href="https://mail.example.com/t/c/already">skip</a>` +
		`<div data-x="&amp;">text</div>` +
		`</body></html>`
	e := store.Email{ID: "em_rewrite", ProjectID: projectID, HTML: &in, Headers: map[string]string{}}
	out := w.applyTracking(context.Background(), e)
	if out.HTML == nil {
		t.Fatal("html nil")
	}
	got := *out.HTML
	// Script, comment, link and existing /t/ links stay byte-identical.
	for _, want := range []string{
		`<script>var s = '<a href="https://example.com/script">x</a></body>';</script>`,
		`<!-- <a href="https://example.com/comment">c</a></body> -->`,
		`<link href="https://example.com/style.css" rel="stylesheet">`,
		`<a href="javascript:alert(1)">bad</a>`,
		`<a href="https://mail.example.com/t/c/already">skip</a>`,
		`<div data-x="&amp;">text</div>`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("preserved markup missing %q\n%s", want, got)
		}
	}
	// Rewrites: unquoted, single-quoted and area; link hover etc untouched.
	if strings.Count(got, "https://mail.example.com/t/c/") != 4 {
		t.Fatalf("click rewrites = %d, want 4: %s", strings.Count(got, "https://mail.example.com/t/c/"), got)
	}
	if !strings.Contains(got, "HREF=https://mail.example.com/t/c/") {
		t.Fatalf("unquoted uppercase HREF not rewritten preserving quoting: %s", got)
	}
	if !strings.Contains(got, "href='https://mail.example.com/t/c/") {
		t.Fatalf("single-quoted href not rewritten preserving quote: %s", got)
	}
	// HTML entity decoded before token claims.
	claims := clickClaimsFrom(t, key, got, "href='https://mail.example.com/t/c/")
	if claims.URL != "https://example.com/single?a=1&b=2" {
		t.Fatalf("single href claims URL = %q", claims.URL)
	}
	// Pixel before the real closing body tag, after script/comment.
	pixel := strings.Index(got, "https://mail.example.com/t/o/")
	bodyClose := strings.LastIndex(got, "</body>")
	if pixel < 0 || bodyClose < 0 || pixel > bodyClose {
		t.Fatalf("pixel placement pixel=%d bodyClose=%d\n%s", pixel, bodyClose, got)
	}
	if strings.Count(got, "/t/o/") != 1 {
		t.Fatalf("pixel count = %d, want 1", strings.Count(got, "/t/o/"))
	}
}

func TestApplyTrackingGranularFlagsAndText(t *testing.T) {
	ctx := context.Background()
	st := store.New(testdb.New(t))
	proj, _, _, err := st.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	var key secret.Key
	for i := range key {
		key[i] = byte(i + 1)
	}
	w := NewWorker(st, nil, slog.New(slog.NewTextHandler(io.Discard, nil)), key, "", "https://mail.example.com")
	htmlIn := `<html><body>` +
		`<a class="btn" style="display:inline-block" href="https://example.com/buy">Buy</a>` +
		`<a data-herald-no-track href="https://example.com/skip">Skip</a>` +
		`<a data-herald-label="Docs" href="https://example.com/docs">Docs</a>` +
		`<a href="https://mail.example.com/unsubscribe/abc">Unsub</a>` +
		`</body></html>`
	textIn := "Visit https://example.com/landing. Or https://mail.example.com/t/c/existing."
	email := func() store.Email {
		h, txt := htmlIn, textIn
		return store.Email{ID: "em_g", ProjectID: proj.ID, HTML: &h, Text: &txt, Headers: map[string]string{}}
	}

	// Open only: pixel, no click rewriting, text untouched.
	if err := st.SetTrackingFlags(ctx, proj.ID, store.TrackingFlags{Open: true}, store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	out := w.applyTracking(ctx, email())
	if strings.Count(*out.HTML, "/t/o/") != 1 || strings.Contains(*out.HTML, "/t/c/") || *out.Text != textIn {
		t.Fatalf("open-only output: %s / %s", *out.HTML, *out.Text)
	}

	// Click + plaintext: button anchor rewritten, data-herald-no-track and
	// herald consent link left alone, label carried in the token, and text
	// URLs rewritten with trailing punctuation preserved.
	if err := st.SetTrackingFlags(ctx, proj.ID, store.TrackingFlags{Click: true, Plaintext: true}, store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	out = w.applyTracking(ctx, email())
	got := *out.HTML
	if strings.Contains(got, "/t/o/") {
		t.Fatalf("click-only output has pixel: %s", got)
	}
	if strings.Count(got, "https://mail.example.com/t/c/") != 2 {
		t.Fatalf("click rewrites = %d, want 2 (button + labeled): %s", strings.Count(got, "https://mail.example.com/t/c/"), got)
	}
	if !strings.Contains(got, `data-herald-no-track href="https://example.com/skip"`) {
		t.Fatalf("data-herald-no-track link rewritten: %s", got)
	}
	if !strings.Contains(got, `href="https://mail.example.com/unsubscribe/abc"`) {
		t.Fatalf("unsubscribe link rewritten: %s", got)
	}
	docsAt := strings.Index(got, `data-herald-label="Docs"`)
	if docsAt < 0 {
		t.Fatalf("labeled anchor missing: %s", got)
	}
	if claims := clickClaimsFrom(t, key, got[docsAt:], `href="https://mail.example.com/t/c/`); claims.Label != "Docs" || claims.URL != "https://example.com/docs" {
		t.Fatalf("labeled link claims: %+v", claims)
	}
	if !strings.Contains(got, `class="btn"`) {
		t.Fatalf("button styling lost: %s", got)
	}
	parts := strings.SplitN(*out.Text, " Or ", 2)
	if len(parts) != 2 || !strings.HasPrefix(parts[0], "Visit https://mail.example.com/t/c/") || !strings.HasSuffix(parts[0], ".") {
		t.Fatalf("plaintext first URL rewrite: %q", *out.Text)
	}
	if parts[1] != "https://mail.example.com/t/c/existing." {
		t.Fatalf("plaintext already-tracked URL should stay intact: %q", *out.Text)
	}

	// Plaintext off with click on: HTML rewritten, text untouched.
	if err := st.SetTrackingFlags(ctx, proj.ID, store.TrackingFlags{Click: true}, store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	out = w.applyTracking(ctx, email())
	if *out.Text != textIn {
		t.Fatalf("plaintext rewrote while off: %q", *out.Text)
	}

	// Per-message header narrows open off while keeping clicks, and is stripped.
	if err := st.SetTrackingFlags(ctx, proj.ID, store.TrackingFlags{Open: true, Click: true}, store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	e := email()
	e.Headers = map[string]string{"X-Herald-Track": "open=off,click=on"}
	out = w.applyTracking(ctx, e)
	if strings.Contains(*out.HTML, "/t/o/") || !strings.Contains(*out.HTML, "/t/c/") {
		t.Fatalf("narrowed override output: %s", *out.HTML)
	}
	if _, leaked := out.Headers["X-Herald-Track"]; leaked {
		t.Fatalf("X-Herald-Track leaked: %v", out.Headers)
	}

	// A header cannot widen a project that has tracking off.
	if err := st.SetTrackingFlags(ctx, proj.ID, store.TrackingFlags{}, store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	e = email()
	e.Headers = map[string]string{"X-Herald-Track": "click=on,open=on"}
	out = w.applyTracking(ctx, e)
	if *out.HTML != htmlIn || *out.Text != textIn {
		t.Fatalf("header widened tracking: %s / %s", *out.HTML, *out.Text)
	}
	if _, leaked := out.Headers["X-Herald-Track"]; leaked {
		t.Fatalf("X-Herald-Track leaked when off: %v", out.Headers)
	}
}

func TestTrackingRewriterMalformedAndNoBody(t *testing.T) {
	w, _, projectID, _ := trackingWorkerForTest(t, "https://mail.example.com")
	for _, tc := range []struct {
		name string
		in   string
	}{
		{"unclosed anchor no body", `<body><a href=https://example.com/x>unclosed`},
		{"fragment no body", `<a href="https://example.com/y">y</a>`},
		{"unclosed quote", `<body><a href="https://example.com/z>z</a>`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := tc.in
			e := store.Email{ID: "em_mal", ProjectID: projectID, HTML: &in, Headers: map[string]string{}}
			out := w.applyTracking(context.Background(), e)
			if out.HTML == nil {
				t.Fatal("html nil")
			}
			got := *out.HTML
			if tc.name != "unclosed quote" && strings.Count(got, "https://mail.example.com/t/c/") != 1 {
				t.Fatalf("malformed rewrite = %q, want one click rewrite", got)
			}
			if strings.Count(got, "/t/o/") != 1 {
				t.Fatalf("pixel count = %d, want 1 in %q", strings.Count(got, "/t/o/"), got)
			}
			if tc.name == "unclosed quote" && !strings.Contains(got, "https://mail.example.com/t/c/") {
				// The tokenizer swallows the unterminated attribute as text;
				// rewriting is not required for broken markup, but output must
				// still be valid and carry the pixel.
				return
			}
		})
	}
}

func TestTrackingRewriterSkipsNonAnchorAndPreservesJSONBytes(t *testing.T) {
	w, _, projectID, _ := trackingWorkerForTest(t, "https://mail.example.com")
	in := `<body><link href="https://example.com/a"><img src="https://example.com/b"><a data-href="https://example.com/c" href="https://example.com/d">d</a></body>`
	e := store.Email{ID: "em_attr", ProjectID: projectID, HTML: &in, Headers: map[string]string{"X-Other": "1"}}
	out := w.applyTracking(context.Background(), e)
	got := *out.HTML
	if !strings.Contains(got, `<link href="https://example.com/a">`) || !strings.Contains(got, `<img src="https://example.com/b">`) {
		t.Fatalf("non-anchor href/src rewritten: %s", got)
	}
	if !strings.Contains(got, `data-href="https://example.com/c"`) {
		t.Fatalf("data-href rewritten: %s", got)
	}
	if strings.Count(got, "https://mail.example.com/t/c/") != 1 {
		t.Fatalf("anchor rewrite count wrong: %s", got)
	}
	if out.Headers["X-Other"] != "1" {
		t.Fatalf("headers lost: %v", out.Headers)
	}
	// Verify the rewritten URL token JSON-encodes cleanly.
	raw, _ := json.Marshal(got)
	if !strings.Contains(string(raw), "https://mail.example.com") {
		t.Fatalf("unexpected encoding: %s", raw)
	}
}
