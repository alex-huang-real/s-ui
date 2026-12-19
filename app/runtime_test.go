package app

import (
	"os"
	"testing"

	"github.com/alireza0/s-ui/config"
	"github.com/alireza0/s-ui/database"
	"github.com/alireza0/s-ui/database/model"
	"github.com/alireza0/s-ui/service"
)

func TestRuntimeModes(t *testing.T) {
	for _, mode := range []string{"invalid", "legacy", "shadow", "controller"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("SUI_DB_FOLDER", t.TempDir())
			a := NewApp()
			err := a.InitMode(mode)
			if mode == "invalid" {
				if err == nil {
					t.Fatal("accepted unknown runtime")
				}
				if _, err = os.Stat(config.GetDBPath()); !os.IsNotExist(err) {
					t.Fatal("touched database before mode validation")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			db := database.GetDB()
			pool, err := db.DB()
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()
			if (a.GetCore() == nil) != (mode == "controller") || service.EmbeddedEnabled() != (mode != "controller") {
				t.Fatal("unexpected local runtime")
			}
			if mode != "controller" {
				return
			}
			if _, err = os.Stat("../web/html/index.html"); os.IsNotExist(err) {
				t.Skip("requires built web/html assets for HTTP lifecycle")
			}
			for k, v := range map[string]string{"webListen": "127.0.0.1", "subListen": "127.0.0.1", "webPort": "0", "subPort": "0"} {
				result := db.Model(&model.Setting{}).Where("key = ?", k).Update("value", v)
				if result.Error != nil || result.RowsAffected != 1 {
					t.Fatalf("test listener %s: %v", k, result.Error)
				}
			}
			if err := a.Start(); err != nil {
				t.Fatal(err)
			}
			defer a.Stop()
			if err := a.RestartApp(); err != nil {
				t.Fatal(err)
			}
			if a.GetCore() != nil || service.EmbeddedEnabled() {
				t.Fatal("restart changed runtime mode")
			}
		})
	}
}
