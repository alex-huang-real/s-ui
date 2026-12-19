package cronjob

import (
	"testing"
	"time"

	"github.com/alireza0/s-ui/service"
)

func TestControllerSchedules(t *testing.T) {
	defer service.InitRuntime("legacy", nil)
	for mode, count := range map[string]int{"legacy": 6, "shadow": 6, "controller": 4} {
		service.InitRuntime(mode, nil)
		c := NewCronJob()
		if err := c.Start(time.UTC, 30, 60); err != nil {
			t.Fatal(err)
		}
		c.Stop()
		if got := len(c.cron.Entries()); got != count {
			t.Fatalf("%s: %d jobs", mode, got)
		}
		for _, entry := range c.cron.Entries() {
			switch entry.Job.(type) {
			case *CheckCoreJob, *StatsJob:
				if mode == "controller" {
					t.Fatal("local job scheduled in controller mode")
				}
			}
		}
	}
}
