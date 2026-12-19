//go:build linux || windows

package ownership

import (
	"path/filepath"
	"testing"
)

func TestExclusiveOwner(t *testing.T) {
	path := filepath.Join(t.TempDir(), "core.lock")
	if _, err := Acquire("relative"); err == nil {
		t.Fatal("accepted relative lock")
	}
	release, err := Acquire(path)
	if err != nil {
		t.Fatal(err)
	}
	if second, err := Acquire(path); err == nil {
		second()
		t.Fatal("two owners")
	}
	release()
	next, err := Acquire(path)
	if err != nil {
		t.Fatal(err)
	}
	next()
}
