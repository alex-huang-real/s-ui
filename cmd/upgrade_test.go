//go:build cgo

package cmd

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/alireza0/s-ui/config"
	"github.com/alireza0/s-ui/database"
	"github.com/alireza0/s-ui/database/model"
	"github.com/mattn/go-sqlite3"
)

func legacyUpgradeDatabase(t *testing.T, path string) {
	t.Helper()
	if err := database.InitDB(path); err != nil {
		t.Fatal(err)
	}
	db := database.GetDB()
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := db.Exec("ALTER TABLE clients DROP COLUMN sub_token").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT OR REPLACE INTO settings(key, value) VALUES('version', '1.6.0')").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Omit("SubToken").Create(&model.Client{
		Name: "existing", Remark: "keep me", Enable: true, Up: 77, Down: 12, Expiry: 1840000000,
		Config: json.RawMessage(`{}`), Inbounds: json.RawMessage(`[]`), Links: json.RawMessage(`[]`),
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("CREATE TABLE custom_data (note TEXT); INSERT INTO custom_data(rowid,note) VALUES(73, 'keep me')").Error; err != nil {
		t.Fatal(err)
	}
}

func checkUpgradeDB(t *testing.T, path, version string, migrated bool) {
	t.Helper()
	db, err := sql.Open("sqlite3", sqliteUpgradeDSN(path, "ro"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var value, remark string
	var up, down, expiry, rowid int
	if err := db.QueryRow("SELECT value FROM settings WHERE key = 'version'").Scan(&value); err != nil || value != version {
		t.Fatalf("version %q, want %q: %v", value, version, err)
	}
	if err := db.QueryRow("SELECT remark, up, down, expiry FROM clients WHERE name = 'existing'").Scan(&remark, &up, &down, &expiry); err != nil || remark != "keep me" || up != 77 || down != 12 || expiry != 1840000000 {
		t.Fatalf("existing client changed: %q %d %d %d, %v", remark, up, down, expiry, err)
	}
	if err := db.QueryRow("SELECT rowid FROM custom_data").Scan(&rowid); err != nil || rowid != 73 {
		t.Fatalf("SQLite custom rowid changed: %d, %v", rowid, err)
	}
	var tokens int
	if err := db.QueryRow("SELECT count(*) FROM pragma_table_info('clients') WHERE name = 'sub_token'").Scan(&tokens); err != nil || (tokens == 1) != migrated {
		t.Fatalf("unexpected token column count %d: %v", tokens, err)
	}
	if migrated {
		var token string
		if err := db.QueryRow("SELECT sub_token FROM clients WHERE name = 'existing'").Scan(&token); err != nil || len(token) != 43 {
			t.Fatalf("token did not backfill: %v", err)
		}
	}
}

func TestUpgradeInstallationKeepsOriginalOnMigrationFailure(t *testing.T) {
	dir := t.TempDir()
	installed := filepath.Join(dir, "sui")
	newBinary := filepath.Join(dir, "sui-new")
	dbPath := filepath.Join(dir, "alternate.db")
	if err := os.WriteFile(installed, []byte("original"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newBinary, []byte("update"), 0755); err != nil {
		t.Fatal(err)
	}
	legacyUpgradeDatabase(t, dbPath)
	var actions []string
	stopStart := func(action string) error {
		actions = append(actions, action)
		return nil
	}
	failure := errors.New("simulated migration failure after schema preparation")
	err := upgradeInstallation(installed, newBinary, dbPath, stopStart, func(staged string) error {
		dsn := strings.Replace(sqliteUpgradeDSN(dbPath, "rw"), "_busy_timeout=5000", "_busy_timeout=100", 1)
		original, err := sql.Open("sqlite3", dsn)
		if err != nil {
			return err
		}
		defer original.Close()
		_, err = original.Exec("INSERT INTO custom_data(note) VALUES('unsnapshotted write')")
		var sqlErr sqlite3.Error
		if !errors.As(err, &sqlErr) || (sqlErr.Code != sqlite3.ErrBusy && sqlErr.Code != sqlite3.ErrLocked) {
			return fmt.Errorf("expected the original database to block a concurrent write, got %v", err)
		}
		if err := prepareDatabase(staged); err != nil {
			return err
		}
		checkUpgradeDB(t, staged, config.GetVersion(), true)
		return failure
	})
	if !errors.Is(err, failure) || !reflect.DeepEqual(actions, []string{"stop", "start"}) {
		t.Fatalf("unexpected upgrade result: %v, actions %v", err, actions)
	}
	if contents, err := os.ReadFile(installed); err != nil || string(contents) != "original" {
		t.Fatalf("original executable was replaced: %v", err)
	}
	checkUpgradeDB(t, dbPath, "1.6.0", false)
	backups, err := filepath.Glob(filepath.Join(dir, ".s-ui-before-upgrade-*", "alternate.db"))
	if err != nil || len(backups) != 1 {
		t.Fatalf("expected one pre-upgrade snapshot, found %v: %v", backups, err)
	}
	checkUpgradeDB(t, backups[0], "1.6.0", false)
}

func TestUpgradeInstallationActivatesMigratedSQLite(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("activation renames the old database while holding an exclusive SQLite lock on Linux")
	}
	dir := t.TempDir()
	installed := filepath.Join(dir, "sui")
	newBinary := filepath.Join(dir, "sui-new")
	dbPath := filepath.Join(dir, "alternate.db")
	if err := os.WriteFile(installed, []byte("original"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newBinary, []byte("update"), 0755); err != nil {
		t.Fatal(err)
	}
	legacyUpgradeDatabase(t, dbPath)
	var actions []string
	if err := upgradeInstallation(installed, newBinary, dbPath, func(action string) error {
		actions = append(actions, action)
		return nil
	}, prepareDatabase); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(actions, []string{"stop", "start"}) {
		t.Fatalf("unexpected service actions %v", actions)
	}
	if contents, err := os.ReadFile(installed); err != nil || string(contents) != "update" {
		t.Fatalf("new executable not installed: %v", err)
	}
	checkUpgradeDB(t, dbPath, config.GetVersion(), true)
}

func TestRollbackExecutableSurvivesReinstall(t *testing.T) {
	d := t.TempDir()
	old, cur := filepath.Join(d, "old"), filepath.Join(d, "sui")
	for name, content := range map[string]string{old: "old", cur: "new"} {
		if err := os.WriteFile(name, []byte(content), 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := keepPreviousExecutable(old, cur); err != nil {
		t.Fatal(err)
	}
	if err := keepPreviousExecutable(cur, cur); err != nil {
		t.Fatal(err)
	}
	if b, e := os.ReadFile(cur + ".previous"); e != nil || string(b) != "old" {
		t.Fatalf("lost original binary: %v", e)
	}
}

func TestPrepareDatabasePreservesExistingSubscriptionToken(t *testing.T) {
	path := filepath.Join(t.TempDir(), "existing.db")
	source, err := sql.Open("sqlite3", sqliteUpgradeDSN(path, "rwc"))
	if err != nil {
		t.Fatal(err)
	}
	const token = "existing-token-before-upgrade"
	_, err = source.Exec(`
		CREATE TABLE settings (id INTEGER PRIMARY KEY, key TEXT, value TEXT);
		INSERT INTO settings(key, value) VALUES ('version', '1.6.8');
		CREATE TABLE clients (id INTEGER PRIMARY KEY, name TEXT, sub_token TEXT NOT NULL DEFAULT '');
		INSERT INTO clients(id, name, sub_token) VALUES (7, 'existing', ?);
	`, token)
	if closeErr := source.Close(); err != nil || closeErr != nil {
		t.Fatal(errors.Join(err, closeErr))
	}
	if err := prepareDatabase(path); err != nil {
		t.Fatal(err)
	}

	migrated, err := sql.Open("sqlite3", sqliteUpgradeDSN(path, "ro"))
	if err != nil {
		t.Fatal(err)
	}
	defer migrated.Close()
	var gotVersion, gotToken string
	if err := migrated.QueryRow("SELECT value FROM settings WHERE key = 'version'").Scan(&gotVersion); err != nil || gotVersion != config.GetVersion() {
		t.Fatalf("database version %q, want %q: %v", gotVersion, config.GetVersion(), err)
	}
	if err := migrated.QueryRow("SELECT sub_token FROM clients WHERE id = 7").Scan(&gotToken); err != nil || gotToken != token {
		t.Fatalf("existing subscription token changed: %v", err)
	}
}

func TestUpgradeSnapshotIncludesUncheckpointedWAL(t *testing.T) {
	dir := t.TempDir()
	sourcePath := filepath.Join(dir, "live.db")
	source, err := sql.Open("sqlite3", sqliteUpgradeDSN(sourcePath, "rwc"))
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	source.SetMaxOpenConns(1)
	if _, err := source.Exec("PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; CREATE TABLE sample (name TEXT); INSERT INTO sample(rowid, name) VALUES (73, 'from WAL')"); err != nil {
		t.Fatal(err)
	}
	wal, err := os.Stat(sourcePath + "-wal")
	if err != nil || wal.Size() == 0 {
		t.Fatalf("fixture did not create a WAL with pending data: %v", err)
	}
	snapshotPath := filepath.Join(dir, "snapshot.db")
	if err := backupSQLite(source, snapshotPath); err != nil {
		t.Fatal(err)
	}
	snapshot, err := sql.Open("sqlite3", sqliteUpgradeDSN(snapshotPath, "ro"))
	if err != nil {
		t.Fatal(err)
	}
	defer snapshot.Close()
	var name string
	if err := snapshot.QueryRow("SELECT name FROM sample WHERE rowid=73").Scan(&name); err != nil || name != "from WAL" {
		t.Fatalf("snapshot lacks the row from WAL: %q (%v)", name, err)
	}
}
