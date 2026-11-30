package cmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/alireza0/s-ui/config"
)

func TestUpgradeDatabasePathUsesServiceEnvironment(t *testing.T) {
	dir := t.TempDir()
	process := filepath.Join(dir, "proc")
	for _, path := range []string{process, filepath.Join(dir, "named volume"), filepath.Join(dir, "db")} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(dir, filepath.Join(process, "cwd")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(process, "cmdline"), []byte(filepath.Join(dir, "sui")+"\x00"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ environment, folder string }{
		{"OTHER_VAR=ignore\x00SUI_DB_FOLDER=named volume\x00", "named volume"},
		{"SUI_DB_FOLDER=\x00", "db"},
	} {
		want := filepath.Join(dir, tc.folder, config.GetName()+".db")
		if err := os.WriteFile(want, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(process, "environ"), []byte(tc.environment), 0600); err != nil {
			t.Fatal(err)
		}
		got, err := databasePathFromProcess(process)
		if got != want || err != nil {
			t.Fatalf("database path %q, want %q: %v", got, want, err)
		}
	}
}
