package migrations

import "embed"

// FS embeds all SQL migration files so migrations ship inside the compiled binary.
//
//go:embed *.sql
var FS embed.FS
