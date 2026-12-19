package service

import (
	"testing"

	"github.com/alireza0/s-ui/internal/fleet"
)

func TestTelemetryWatchLifecycle(t *testing.T) {
	key := "remote:test-lifecycle"
	if TelemetryDirective(key) != nil {
		t.Fatal("expected nil directive before watch")
	}
	WatchTelemetry(key, []string{"cpu", "mem", "invalid"})
	dir := TelemetryDirective(key)
	if dir == nil {
		t.Fatal("expected active directive")
	}
	if dir.IntervalSec != 2 {
		t.Fatalf("got interval %d, want 2", dir.IntervalSec)
	}
	if len(dir.Fields) != 2 || dir.Fields[0] != "cpu" || dir.Fields[1] != "mem" {
		t.Fatalf("unexpected fields: %v", dir.Fields)
	}
	cpu := 12.5
	RecordTelemetry(key, &fleet.Telemetry{CPU: &cpu})
	snap, watching, updatedAt := LatestTelemetry(key)
	if !watching || updatedAt == 0 || snap == nil || snap.CPU == nil || *snap.CPU != 12.5 {
		t.Fatalf("unexpected latest telemetry: snap=%+v watching=%v updatedAt=%d", snap, watching, updatedAt)
	}
}
