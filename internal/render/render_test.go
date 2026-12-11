package render_test

import (
	"errors"
	"reflect"
	"testing"

	"github.com/Dvorinka/herald/internal/render"
)

func str(s string) *string { return &s }

func TestVariablesFirstUseOrder(t *testing.T) {
	got := render.Variables(str("Hi {{name}}, again {{ name }}"), str("{{{raw}}} {{name}} {{other}}"))
	want := []string{"name", "raw", "other"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Variables = %v, want %v", got, want)
	}
	if got := render.Variables(nil, str("no placeholders")); len(got) != 0 {
		t.Fatalf("Variables(no placeholders) = %v, want empty", got)
	}
}

func TestRenderEscapesHTMLDoubleBracesOnly(t *testing.T) {
	out, err := render.Render(render.Input{
		Subject: "Hi {{name}}",
		HTML:    str("<p>{{name}}</p><p>{{{name}}}</p>"),
		Text:    str("Hi {{name}} {{{name}}}"),
	}, map[string]string{"name": "<b>Ada</b>"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Subject != "Hi <b>Ada</b>" {
		t.Fatalf("subject = %q, want raw value", out.Subject)
	}
	if *out.HTML != "<p>&lt;b&gt;Ada&lt;/b&gt;</p><p><b>Ada</b></p>" {
		t.Fatalf("html = %q, want escaped double and raw triple", *out.HTML)
	}
	if *out.Text != "Hi <b>Ada</b> <b>Ada</b>" {
		t.Fatalf("text = %q, want raw values", *out.Text)
	}
	if !reflect.DeepEqual(out.Variables, []string{"name"}) {
		t.Fatalf("variables = %v", out.Variables)
	}
}

func TestRenderMissingVariablesNamesThemInOrder(t *testing.T) {
	_, err := render.Render(render.Input{
		Subject: "{{b}} {{a}}",
		Text:    str("{{b}} {{c}}"),
	}, map[string]string{"a": "1", "extra": "ignored"})
	var missing *render.MissingError
	if !errors.As(err, &missing) {
		t.Fatalf("err = %v, want MissingError", err)
	}
	if !reflect.DeepEqual(missing.Names, []string{"b", "c"}) {
		t.Fatalf("missing = %v, want [b c]", missing.Names)
	}
}

func TestMalformedPlaceholders(t *testing.T) {
	for _, bad := range []string{"Hi {{name}", "Hi {{}}", "Hi {{1name}}", "Hi {{{name}}", "Hi {{na-me}}"} {
		if err := render.Validate(str(bad)); !errors.Is(err, render.ErrMalformed) {
			t.Errorf("Validate(%q) = %v, want ErrMalformed", bad, err)
		}
		if _, err := render.Render(render.Input{Subject: bad}, map[string]string{"name": "x"}); !errors.Is(err, render.ErrMalformed) {
			t.Errorf("Render(%q) err = %v, want ErrMalformed", bad, err)
		}
	}
	for _, good := range []string{"Hi {name}", "Hi }}", "no placeholders"} {
		if err := render.Validate(str(good)); err != nil {
			t.Errorf("Validate(%q) = %v, want nil", good, err)
		}
	}
}

func TestRenderPreservesNilParts(t *testing.T) {
	out, err := render.Render(render.Input{Subject: "S", Text: str("T")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if out.HTML != nil || *out.Text != "T" {
		t.Fatalf("out = %+v, want nil HTML and text T", out)
	}
}

func TestName(t *testing.T) {
	for _, ok := range []string{"a", "_x1", "user_name"} {
		if !render.Name(ok) {
			t.Errorf("Name(%q) = false, want true", ok)
		}
	}
	for _, bad := range []string{"", "1a", "a-b", "a.b", "a b"} {
		if render.Name(bad) {
			t.Errorf("Name(%q) = true, want false", bad)
		}
	}
}
