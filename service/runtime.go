package service

import (
	"errors"

	"github.com/alireza0/s-ui/core"
	"github.com/alireza0/s-ui/internal/fleet"
	"github.com/alireza0/s-ui/logger"
)

// Initialized once before HTTP handlers or scheduled jobs start. SIGHUP
// reuses the same runtime. Restoring a database cannot change ownership.
var runtimeMode = "legacy"
var ErrNoLocalCore = errors.New("controller mode has no embedded core")

func ValidateRuntimeMode(mode string) error {
	switch mode {
	case "legacy", "shadow", "controller":
		return nil
	default:
		return errors.New("invalid runtime mode: expected legacy, shadow or controller")
	}
}

func InitRuntime(mode string, c *core.Core) *ConfigService {
	if mode == "controller" {
		c = nil
	}
	runtimeMode = mode
	corePtr = c
	return &ConfigService{}
}

func RuntimeMode() string   { return runtimeMode }
func EmbeddedEnabled() bool { return runtimeMode != "controller" }
func localRunning() bool    { return corePtr != nil && corePtr.IsRunning() }
func localBox() *core.Box {
	if corePtr == nil {
		return nil
	}
	return corePtr.GetInstance()
}

func checkShadow(raw []byte) {
	if runtimeMode != "shadow" {
		return
	}
	// Never log raw configuration, paths, credentials or user identifiers.
	logger.Info("shadow fleet comparison (no deployment): ", fleet.CompareEmbedded(raw))
}
