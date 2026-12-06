// Package db opens the database (ID-013) and brings its schema to
// SchemaVersion at startup (ID-019).
//
// The schema is code-first: internal/db/ent/schema defines every table and the
// generated Ent client (internal/db/ent) is how the stores read and write. The
// default database is embedded SQLite with WAL enabled (ID-017); the driver is
// modernc.org/sqlite (pure Go) to preserve the single static binary, since cgo
// would forfeit it.
//
// Regenerate the client after changing the schema, with a Go toolchain whose
// export data golang.org/x/tools can read (go1.27.3's is too new for the
// current x/tools, so pin the generator to an older one):
//
//	GOTOOLCHAIN=go1.27.0 go generate ./internal/db/ent
//
// and raise SchemaVersion.
//
// The hand-written SQL migrations in internal/db/migrations are frozen. They
// remain only to bring a database created before the move to Ent up to
// version 9, from which Open hands it to Ent.
package db
