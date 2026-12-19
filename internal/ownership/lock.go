// Package ownership coordinates embedded and agent processes on one host.
package ownership

import (
	"errors"
	"os"
	"path/filepath"
)

// Acquire is opt-in for existing installations. Both owners must use the
// same persistent local file. Never unlink the inode while a holder exists.
func Acquire(path string) (func(), error) {
	if path == "" {
		return func() {}, nil
	}
	if !filepath.IsAbs(path) {
		return nil, errors.New("SUI_RUNTIME_LOCK must be absolute")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = lock(f); err != nil {
		f.Close()
		return nil, err
	}
	return func() { _ = f.Close() }, nil
}
