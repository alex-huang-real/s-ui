//go:build !cgo

package cmd

import (
	"database/sql"
	"errors"
)

func backupSQLite(_ *sql.DB, _ string) error {
	return errors.New("SQLite backup requires a CGO build")
}
