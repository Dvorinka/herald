package mjml

import (
	"errors"
	"strings"
	"testing"
)

func TestCompileCommonLayout(t *testing.T) {
	src := `<mjml><mj-head><mj-title>Welcome</mj-title></mj-head><mj-body background-color="#f6f6f6">
		<mj-section background-color="#ffffff" padding="20px">
			<mj-column width="50%">
				<mj-text font-size="18px" color="#111111">Hello {{name}}, <b>welcome</b></mj-text>
				<mj-button href="{{url}}" background-color="#000000">Open</mj-button>
			</mj-column>
			<mj-column width="50%">
				<mj-image src="https://example.com/logo.png" alt="Logo" width="120" />
				<mj-divider />
				<mj-spacer height="24" />
				<mj-raw><span>raw {{x}}</span></mj-raw>
			</mj-column>
		</mj-section>
	</mj-body></mjml>`
	out, err := Compile(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"<!doctype html>", "<title>Welcome</title>", "Hello {{name}}, <b>welcome</b>",
		`href="{{url}}"`, "Open", `src="https://example.com/logo.png"`, `alt="Logo"`,
		"width:120px", "<hr", "height:24px", "<span>raw {{x}}</span>", "background-color:#f6f6f6",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("compiled HTML missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "<mj-") {
		t.Fatalf("compiled HTML still has MJML tags: %s", out)
	}
}

func TestCompileRejectsMalformedAndUnsupported(t *testing.T) {
	for _, src := range []string{
		"",
		"<html><body>nope</body></html>",
		"<mjml><mj-body><mj-section><mj-column><mj-text>unclosed</mj-column></mj-section></mj-body></mjml>",
		"<mjml><mj-body><mj-section><mj-text>outside column</mj-text></mj-section></mj-body></mjml>",
		"<mjml><mj-body><mj-section><mj-column><mj-unknown>no</mj-unknown></mj-column></mj-section></mj-body></mjml>",
		"<mjml><mj-body><mj-section><mj-column><mj-image /></mj-column></mj-section></mj-body></mjml>",
		"<mjml><mj-body><mj-section /></mj-body></mjml>",
		"<mjml><mj-body /></mjml>",
	} {
		if _, err := Compile(src); !errors.Is(err, ErrInvalid) {
			t.Fatalf("Compile(%q) err = %v, want ErrInvalid", src, err)
		}
	}
}
