//go:build cgo

package cmd

import (
	"context"
	"database/sql"
	"errors"

	"github.com/mattn/go-sqlite3"
)

// Use SQLite's backup API so every table and rowid in the original is kept.
func backupSQLite(source *sql.DB, path string) error {
	destination, err := sql.Open("sqlite3", sqliteUpgradeDSN(path, "rwc"))
	if err != nil {
		return err
	}
	defer destination.Close()
	ctx := context.Background()
	from, err := source.Conn(ctx)
	if err != nil {
		return err
	}
	defer from.Close()
	to, err := destination.Conn(ctx)
	if err != nil {
		return err
	}
	defer to.Close()
	return from.Raw(func(src any) error {
		return to.Raw(func(dst any) error {
			backup, err := dst.(*sqlite3.SQLiteConn).Backup("main", src.(*sqlite3.SQLiteConn), "main")
			if err != nil {
				return err
			}
			done, err := backup.Step(-1)
			if err == nil && !done {
				err = errors.New("SQLite did not complete the backup")
			}
			return errors.Join(err, backup.Finish())
		})
	})
}
