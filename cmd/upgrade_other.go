//go:build !linux

package cmd

import (
	"errors"
	"os"
)

type upgradeService struct{ init string }

func (upgradeService) control(string) error                { return errors.ErrUnsupported }
func (upgradeService) databasePath(string) (string, error) { return "", errors.ErrUnsupported }
func lockUpgrade(string) (func(), error)                   { return nil, errors.ErrUnsupported }

func setUpgradeFileMetadata(path string, info os.FileInfo) error {
	return os.Chmod(path, info.Mode().Perm())
}
