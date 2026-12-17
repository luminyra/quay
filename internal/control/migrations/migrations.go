// Package migrations holds the control plane's PostgreSQL schema, which
// cask's DB.Migrate applies.
package migrations

import "embed"

// FS holds the migrations, applied in file name order.
//
//go:embed *.sql
var FS embed.FS
