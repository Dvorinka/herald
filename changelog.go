package herald

import _ "embed"

// ChangelogMarkdown embeds the repository CHANGELOG.md so running servers can
// serve release notes offline via GET /v1/instance/changelog.
//
//go:embed CHANGELOG.md
var ChangelogMarkdown string
