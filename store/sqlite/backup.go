package sqlite

import (
	"context"
	"database/sql"
	"net/url"
)

// Backup writes a consistent copy of the database at src into dst with
// SQLite's own VACUUM INTO: a read transaction over src (its WAL
// included), never a copy of the file under a live WAL. dst must not exist.
// src is opened read-only and its schema is not applied.
func Backup(ctx context.Context, src, dst string) error {
	dsn := "file:" + (&url.URL{Path: src}).EscapedPath() + "?mode=ro&_pragma=busy_timeout(5000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return fail(ctx, "open the source database", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, `VACUUM INTO ?`, dst); err != nil {
		return fail(ctx, "copy the database (VACUUM INTO)", err)
	}
	return nil
}
