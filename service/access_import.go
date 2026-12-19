package service

import (
	"errors"

	"github.com/alireza0/s-ui/database/model"
	"gorm.io/gorm"
)

// Check the isolated candidate before closing or replacing the live pool.
// Online restore must not implicitly change the stage or retire a live owner.
func AccessImportValidator(live *gorm.DB) (func(*gorm.DB) error, error) {
	open, err := HandoffOpen(live)
	if err != nil {
		return nil, err
	}
	if open {
		return nil, errors.New("cannot replace database during an open local handoff")
	}
	current, err := AccessState(live)
	if err != nil {
		return nil, err
	}
	return func(candidate *gorm.DB) error {
		state, err := AccessState(candidate)
		if err != nil {
			return err
		}
		open, err := HandoffOpen(candidate)
		if err != nil {
			return err
		}
		if open {
			return errors.New("cannot import an active handoff online")
		}
		if (current.Mode == "" || current.Mode == "legacy") && (state.Mode == "" || state.Mode == "legacy") {
			if candidate.Migrator().HasTable(&model.RemoteNode{}) {
				_, err = buildLegacyGraph(candidate, true)
			}
			return err
		}
		if state.Mode != current.Mode {
			return errors.New("access migration stage differs; convert the backup offline first")
		}
		if err = verifyGraph(candidate); err != nil {
			return err
		}
		return verifyOutput(candidate)
	}, nil
}
