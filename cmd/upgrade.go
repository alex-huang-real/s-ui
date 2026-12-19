package cmd

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/alireza0/s-ui/cmd/migration"
	"github.com/alireza0/s-ui/config"
	"github.com/alireza0/s-ui/database"
)

func applyUpgrade(args []string) error {
	if runtime.GOOS != "linux" || len(args) < 3 || len(args) > 4 ||
		(args[0] != "systemd" && args[0] != "openrc") || config.GetReleaseTag() == "" {
		return errors.New("upgrading an installed service requires a Linux custom release")
	}
	newBinary, err := os.Executable()
	if err != nil {
		return err
	}
	manager := args[2]
	stage := filepath.Dir(newBinary)
	if len(args) == 4 {
		if args[3] != "cleanup-stage" || !strings.HasPrefix(filepath.Base(stage), ".update-") ||
			manager != filepath.Join(stage, "s-ui.sh") || filepath.Dir(args[1]) != filepath.Dir(stage) {
			return errors.New("invalid upgrade staging directory")
		}
		defer os.RemoveAll(stage)
	}
	installed, err := filepath.EvalSymlinks(args[1])
	if err != nil {
		return err
	}
	unlock, err := lockUpgrade(filepath.Join(filepath.Dir(installed), ".s-ui-upgrade.lock"))
	if err != nil {
		return err
	}
	defer unlock()
	service := upgradeService{args[0]}
	dbPath, err := service.databasePath(installed)
	if err != nil {
		return err
	}
	// Make the fork-only management command available before changing the service.
	// Its installation can fail on a read-only /usr/bin independently of SQLite.
	if err := replaceUpgradeManager(manager, "/usr/bin/s-ui"); err != nil {
		return fmt.Errorf("installing the fork management script: %w", err)
	}
	return upgradeInstallation(installed, newBinary, dbPath, service.control, prepareDatabase)
}

// Keep the SQLite file and executable in place until the staged database has
// passed both the historical migrations and the application's schema setup.
func upgradeInstallation(installed, newBinary, dbPath string, control func(string) error, prepare func(string) error) (err error) {
	installedInfo, err := regularUpgradeFile(installed)
	if err != nil {
		return err
	}
	dbInfo, err := regularUpgradeFile(dbPath)
	if err != nil {
		return err
	}
	binStage, err := os.MkdirTemp(filepath.Dir(installed), ".s-ui-executable-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(binStage)
	nextBinary := filepath.Join(binStage, "sui")
	if err := copyUpgradeFile(newBinary, nextBinary, installedInfo); err != nil {
		return err
	}
	backup, err := os.MkdirTemp(filepath.Dir(dbPath), ".s-ui-before-upgrade-")
	if err != nil {
		return err
	}
	keepBackup := false
	defer func() {
		if !keepBackup {
			os.RemoveAll(backup)
		}
	}()
	if err := copyUpgradeFile(installed, filepath.Join(backup, "sui"), installedInfo); err != nil {
		return err
	}
	if err := control("stop"); err != nil {
		return err
	}
	startOnFailure := true
	defer func() {
		if err != nil && startOnFailure {
			err = errors.Join(err, control("start"))
		}
	}()

	source, err := lockSQLite(dbPath)
	if err != nil {
		return fmt.Errorf("quiescing the original SQLite database: %w", err)
	}
	defer source.Close()
	snapshot := filepath.Join(backup, filepath.Base(dbPath))
	if err := backupSQLite(source, snapshot); err != nil {
		return fmt.Errorf("snapshotting SQLite: %w", err)
	}
	if err := os.Chmod(snapshot, 0600); err != nil {
		return err
	}
	if err := verifySQLite(snapshot); err != nil {
		return fmt.Errorf("checking the SQLite snapshot: %w", err)
	}
	keepBackup = true
	fmt.Println("Pre-upgrade backup:", backup)
	preparedDir, err := os.MkdirTemp(backup, "database-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(preparedDir)
	prepared := filepath.Join(preparedDir, filepath.Base(dbPath))
	if err := copyUpgradeFile(snapshot, prepared, dbInfo); err != nil {
		return err
	}
	if err := prepare(prepared); err != nil {
		return fmt.Errorf("migrating the staged SQLite database: %w", err)
	}
	if err := sealSQLite(prepared); err != nil {
		return fmt.Errorf("checking the migrated SQLite database: %w", err)
	}
	if err := setUpgradeFileMetadata(prepared, dbInfo); err != nil {
		return err
	}
	oldBinary := filepath.Join(binStage, "previous")
	if err := os.Link(installed, oldBinary); err != nil {
		return err
	}
	if err := os.Rename(nextBinary, installed); err != nil {
		return err
	}
	// Keep a binary-only rollback alongside the service. The full snapshot
	// remains in the private backup directory. Never roll back live counters.
	if err := keepPreviousExecutable(oldBinary, installed); err != nil {
		if restoreErr := os.Rename(oldBinary, installed); restoreErr != nil {
			startOnFailure = false
			return errors.Join(err, restoreErr)
		}
		return err
	}
	if err := os.Rename(prepared, dbPath); err != nil {
		if restoreErr := os.Rename(oldBinary, installed); restoreErr != nil {
			startOnFailure = false
			return errors.Join(err, fmt.Errorf("restoring original executable from backup %s: %w", backup, restoreErr))
		}
		return err
	}

	// From this point the new service may accept writes. Keep the snapshot for
	// recovery without automatically overwriting changes after activation.
	startOnFailure = false
	if err := source.Close(); err != nil {
		return err
	}
	if err := checkSQLiteSidecars(dbPath, "-journal", "-wal", "-shm"); err != nil {
		return err
	}
	return control("start")
}

func keepPreviousExecutable(previous, current string) error {
	digest := func(path string) (string, error) {
		f, err := os.Open(path)
		if err != nil {
			return "", err
		}
		defer f.Close()
		h := sha256.New()
		_, err = io.Copy(h, f)
		return string(h.Sum(nil)), err
	}
	old, err := digest(previous)
	if err != nil {
		return err
	}
	next, err := digest(current)
	if err != nil || old == next {
		return err
	}
	link := previous + ".rollback"
	if err := os.Link(previous, link); err != nil {
		return err
	}
	return os.Rename(link, current+".previous")
}

func prepareDatabase(path string) error {
	if err := migration.MigratePath(path); err != nil {
		return err
	}
	if err := database.InitDB(path); err != nil {
		return err
	}
	pool, err := database.GetDB().DB()
	if err != nil {
		return err
	}
	return pool.Close()
}

func sqliteUpgradeDSN(path, mode string) string {
	name := filepath.ToSlash(path)
	if !strings.HasPrefix(name, "/") {
		name = "/" + name
	}
	return (&url.URL{Scheme: "file", Path: name, RawQuery: "mode=" + mode + "&_busy_timeout=5000"}).String()
}

func verifySQLite(path string) error {
	db, err := sql.Open("sqlite3", sqliteUpgradeDSN(path, "ro"))
	if err != nil {
		return err
	}
	defer db.Close()
	var result string
	if err := db.QueryRow("PRAGMA quick_check").Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return fmt.Errorf("SQLite quick_check: %s", result)
	}
	return nil
}

func sealSQLite(path string) error {
	db, err := sql.Open("sqlite3", sqliteUpgradeDSN(path, "rw"))
	if err != nil {
		return err
	}
	var mode string
	err = db.QueryRow("PRAGMA journal_mode=DELETE").Scan(&mode)
	err = errors.Join(err, db.Close())
	if err != nil {
		return err
	}
	if mode != "delete" {
		return fmt.Errorf("unable to seal SQLite journal mode: %s", mode)
	}
	return verifySQLite(path)
}

// Hold an SQLite exclusive lock from the final snapshot to activation so a
// second process cannot add writes after the snapshot. DELETE folds the WAL
// into the original file and prevents old sidecars from following the swap.
func lockSQLite(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite3", sqliteUpgradeDSN(path, "rw"))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	err = acquireSQLiteLock(db, path)
	if err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func acquireSQLiteLock(db *sql.DB, path string) error {
	if _, err := db.Exec("PRAGMA locking_mode=EXCLUSIVE"); err != nil {
		return err
	}
	var mode string
	if err := db.QueryRow("PRAGMA journal_mode=DELETE").Scan(&mode); err != nil {
		return err
	}
	if mode != "delete" {
		return fmt.Errorf("unable to close the original SQLite journal: %s", mode)
	}
	if _, err := db.Exec("BEGIN EXCLUSIVE; COMMIT"); err != nil {
		return err
	}
	// SQLite may hold an empty rollback journal while in exclusive mode. It
	// will close that journal before the new service opens the migrated file.
	return checkSQLiteSidecars(path, "-wal", "-shm")
}

func checkSQLiteSidecars(path string, suffixes ...string) error {
	for _, suffix := range suffixes {
		if _, err := os.Lstat(path + suffix); !os.IsNotExist(err) {
			return fmt.Errorf("SQLite sidecar remains: %s", path+suffix)
		}
	}
	return nil
}

func regularUpgradeFile(path string) (os.FileInfo, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("expected a regular file: %s", path)
	}
	return info, nil
}

func copyUpgradeFile(src, dst string, info os.FileInfo) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Sync()
	}
	if err := errors.Join(err, out.Close()); err != nil {
		return err
	}
	return setUpgradeFileMetadata(dst, info)
}

func replaceUpgradeManager(src, dst string) error {
	info, err := regularUpgradeFile(src)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp(filepath.Dir(dst), ".s-ui-manager-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	next := filepath.Join(dir, "s-ui")
	if err := copyUpgradeFile(src, next, info); err != nil {
		return err
	}
	if err := os.Chmod(next, 0755); err != nil {
		return err
	}
	return os.Rename(next, dst)
}
