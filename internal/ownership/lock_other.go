//go:build !linux && !windows

package ownership

import (
	"errors"
	"os"
)

func lock(*os.File) error { return errors.New("SUI_RUNTIME_LOCK unsupported on this platform") }
