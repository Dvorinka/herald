# Docs site

`just docs-build` renders the documentation site into `docs-site/dist/`
(gitignored, like `web/dist/`; only the output directory's `.gitkeep` is committed). The
builder is `scripts/docs-build` — a small Go program using only
dependencies already in `go.mod` (the YAML parser parses
`api/openapi.yaml`; the markdown renderer is in the same file, so no new
tooling or packages were added).

## What it renders

- The home page and recipes from this directory (`docs/site/`).
- The guides in `docs/*.md` listed in the builder's page manifest,
  including the design pointers (`docs/design/system.md` and `docs/design/ui.md`).
- The generated API reference page, from `api/openapi.yaml`: every operation
  grouped by tag with method, path, summary, parameters, request body and
  responses. Generated, never hand-written — the build fails if an
  operation has no `operationId` or `summary`, prints the operation count,
  and fails on any broken internal link in the output.

Relative links between shipped pages are rewritten to the
generated pages; links to files outside the site (ROADMAP, `examples/`, competitor
notes, …) are rewritten to the repository on GitHub, so the generated
site has no broken internal links.

## Serving

The output is plain static files — serve `docs-site/dist/` with any
static host (or `python3 -m http.server -d docs-site/dist`). It is
deliberately **not** embedded in the herald binary and there is no Go
route for it; the dashboard (`web/webui.go`) remains the only embedded
UI.

## Adding a page

1. Add the markdown file (a guide under `docs/`, or under `docs/site/`
   for home/recipes).
2. Add it to the manifest in `scripts/docs-build/main.go`.
3. Run `just docs-build` and check the output listing and link check.

## Verify

```sh
just docs-build   # from a clean tree: writes docs-site/dist/, no network, no node_modules
```
