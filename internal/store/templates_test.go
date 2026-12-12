package store_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func strPtr(s string) *string { return &s }

func TestTemplateLifecycle(t *testing.T) {
	s := store.New(testdb.New(t))
	ctx := context.Background()
	projectID := emailProject(t, s)

	tmpl, err := s.CreateTemplate(ctx, projectID, "invoice", "Invoice {{number}}",
		strPtr("<p>Hi {{name}}, total {{total}}</p>"), strPtr("Hi {{name}}"))
	if err != nil {
		t.Fatal(err)
	}
	if tmpl.Version != 1 || tmpl.ID == "" {
		t.Fatalf("created = %+v, want version 1", tmpl)
	}
	if want := []string{"number", "name", "total"}; !reflect.DeepEqual(tmpl.Variables, want) {
		t.Fatalf("variables = %v, want %v", tmpl.Variables, want)
	}

	if _, err := s.CreateTemplate(ctx, projectID, "invoice", "Again", strPtr("x"), nil); !errors.Is(err, store.ErrExists) {
		t.Fatalf("duplicate name err = %v, want ErrExists", err)
	}

	// A subject-only update appends version 2 and inherits the bodies.
	v2, err := s.UpdateTemplate(ctx, projectID, tmpl.ID, strPtr("Invoice {{number}} (updated)"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if v2.Version != 2 || v2.Subject != "Invoice {{number}} (updated)" || v2.HTML == nil || *v2.HTML != "<p>Hi {{name}}, total {{total}}</p>" {
		t.Fatalf("v2 = %+v, want inherited bodies", v2)
	}

	// Clearing text with an empty string removes just that part.
	v3, err := s.UpdateTemplate(ctx, projectID, tmpl.ID, nil, nil, strPtr(""))
	if err != nil {
		t.Fatal(err)
	}
	if v3.Version != 3 || v3.Text != nil {
		t.Fatalf("v3 = %+v, want version 3 with no text", v3)
	}

	// Clearing the last body part is rejected and appends nothing.
	if _, err := s.UpdateTemplate(ctx, projectID, tmpl.ID, nil, strPtr(""), nil); !errors.Is(err, store.ErrInvalidTemplate) {
		t.Fatalf("clear-both err = %v, want ErrInvalidTemplate", err)
	}

	versions, next, err := s.ListTemplateVersions(ctx, projectID, tmpl.ID, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(versions) != 3 || versions[0].Version != 3 || versions[2].Version != 1 || next != "" {
		t.Fatalf("versions = %+v next=%q, want [3 2 1] no cursor", versions, next)
	}
	// Paging by version cursor walks older versions without repeats.
	page1, next1, err := s.ListTemplateVersions(ctx, projectID, tmpl.ID, "", 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(page1) != 2 || page1[0].Version != 3 || page1[1].Version != 2 || next1 != "2" {
		t.Fatalf("page1 = %+v next=%q, want [3 2] cursor 2", page1, next1)
	}
	page2, next2, err := s.ListTemplateVersions(ctx, projectID, tmpl.ID, next1, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(page2) != 1 || page2[0].Version != 1 || next2 != "" {
		t.Fatalf("page2 = %+v next=%q, want [1] no cursor", page2, next2)
	}
	if _, _, err := s.ListTemplateVersions(ctx, projectID, tmpl.ID, "99", 2); !errors.Is(err, store.ErrInvalidCursor) {
		t.Fatalf("unknown cursor err = %v, want ErrInvalidCursor", err)
	}
	if _, _, err := s.ListTemplateVersions(ctx, projectID, tmpl.ID, "abc", 2); !errors.Is(err, store.ErrInvalidCursor) {
		t.Fatalf("malformed cursor err = %v, want ErrInvalidCursor", err)
	}
	pinned, err := s.GetTemplateVersion(ctx, projectID, tmpl.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if pinned.Subject != "Invoice {{number}}" || pinned.Text == nil {
		t.Fatalf("pinned v1 = %+v, want original content", pinned)
	}
	if _, err := s.GetTemplateVersion(ctx, projectID, tmpl.ID, 99); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown version err = %v, want ErrNotFound", err)
	}

	listed, err := s.ListTemplates(ctx, projectID)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].Version != 3 {
		t.Fatalf("listed = %+v, want one template at v3", listed)
	}
	// Variables come from the stored column (bodies are not selected).
	if want := []string{"number", "name", "total"}; !reflect.DeepEqual(listed[0].Variables, want) {
		t.Fatalf("listed variables = %v, want %v", listed[0].Variables, want)
	}

	if err := s.DeleteTemplate(ctx, projectID, tmpl.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetTemplate(ctx, projectID, tmpl.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("get deleted err = %v, want ErrNotFound", err)
	}
	if _, _, err := s.ListTemplateVersions(ctx, projectID, tmpl.ID, "", 0); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("versions of deleted err = %v, want ErrNotFound", err)
	}
}

func TestTemplateProjectIsolation(t *testing.T) {
	s := store.New(testdb.New(t))
	ctx := context.Background()
	p1 := emailProject(t, s)
	p2, _, _, err := s.CreateProject(ctx, "other", "Other", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	tmpl, err := s.CreateTemplate(ctx, p1, "welcome", "Hi", strPtr("body"), nil)
	if err != nil {
		t.Fatal(err)
	}
	// The same name in another project is a different template.
	if _, err := s.CreateTemplate(ctx, p2.ID, "welcome", "Hi", strPtr("body"), nil); err != nil {
		t.Fatalf("same name in other project: %v", err)
	}
	if _, err := s.GetTemplate(ctx, p2.ID, tmpl.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("cross-project get err = %v, want ErrNotFound", err)
	}
	if _, err := s.UpdateTemplate(ctx, p2.ID, tmpl.ID, strPtr("Hacked"), nil, nil); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("cross-project update err = %v, want ErrNotFound", err)
	}
	if err := s.DeleteTemplate(ctx, p2.ID, tmpl.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("cross-project delete err = %v, want ErrNotFound", err)
	}
}
