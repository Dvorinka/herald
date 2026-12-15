package render

import "testing"

func FuzzRender(f *testing.F) {
	f.Add("Hello {{name}}", "Body {{{name}}}", "Ada")
	f.Add("", "", "")
	f.Add("{{", "{{{", "x")
	f.Add("{{missing}}", "plain", "v")
	f.Fuzz(func(t *testing.T, subject, text, val string) {
		if len(subject) > 8192 || len(text) > 8192 || len(val) > 8192 {
			return
		}
		out, err := Render(Input{Subject: subject, Text: &text}, map[string]string{
			"name": val, "x": val, "missing": val,
		})
		if err != nil {
			return
		}
		if len(out.Subject) > len(subject)+len(val)*16+64 || len(*out.Text) > len(text)+len(val)*16+64 {
			t.Fatalf("rendered output unbounded: subject %d text %d", len(out.Subject), len(*out.Text))
		}
		// Variables must be well-formed names.
		for _, v := range out.Variables {
			if !Name(v) {
				t.Fatalf("render reported invalid variable %q", v)
			}
		}
		_ = Validate(&subject, &text)
		_ = Variables(&subject, &text)
	})
}
