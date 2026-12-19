package service

import (
	"testing"

	"github.com/alireza0/s-ui/database"
)

func TestControllerLifecycle(t *testing.T) {
	lifecycleService(t)
	old := runtimeMode
	t.Cleanup(func() { runtimeMode = old })
	svc := InitRuntime("controller", corePtr)
	if EmbeddedEnabled() || localBox() != nil || localRunning() {
		t.Fatal("controller owns a core")
	}
	if err := svc.StartCore(); err != nil {
		t.Fatal(err)
	}
	if err := svc.restartCoreWithConfig([]byte("not a local config")); err != nil {
		t.Fatal(err)
	}
	if err := svc.RestartCore(); err != ErrNoLocalCore {
		t.Fatal(err)
	}
	for _, enabled := range []bool{true, false} {
		if err := svc.SetMaintenance(enabled); err != ErrNoLocalCore {
			t.Fatal(err)
		}
	}
	if err := svc.StopCore(); err != nil {
		t.Fatal(err)
	}
	info := new(ServerService).GetSingboxInfo()
	if info["running"] != false || info["embedded"] != false || info["mode"] != "controller" {
		t.Fatal(info)
	}
	db := database.GetDB()
	if err := svc.UpdateInboundsUsers(db, []uint{1}); err != nil {
		t.Fatal(err)
	}
	if err := svc.RestartInbounds(db, []uint{1}); err != nil {
		t.Fatal(err)
	}
	if err := new(StatsService).SaveStats(true, 60); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Save("clients", "new", []byte(`{"name":"remote-only","enable":true,"config":{},"inbounds":[],"links":[]}`), "", "test", "localhost"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Save("config", "edit", []byte(`{"log":{"level":"info"}}`), "", "test", "localhost"); err != nil {
		t.Fatal(err)
	}
	if corePtr != nil {
		t.Fatal("save created a local core")
	}
}
