package fleet

import "testing"

func TestNormalizeTelemetryFields(t *testing.T) {
	got := NormalizeTelemetryFields([]string{"cpu", " bad ", "mem", "cpu", "sbd", "net"})
	want := []string{"cpu", "mem", "sbd", "net"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got[%d]=%q, want %q", i, got[i], want[i])
		}
	}
}

func TestCollectTelemetryRequestedFieldsOnly(t *testing.T) {
	got := CollectTelemetry([]string{"sbd"}, SingBoxTelemetry{
		Running: true,
		Mode:    "remote",
		Stats:   &SingBoxStats{Uptime: 42},
	}, "1.6.10", "1.11.0")
	if got == nil {
		t.Fatal("expected telemetry")
	}
	if got.At == 0 {
		t.Fatal("expected timestamp")
	}
	if got.SBD == nil || !got.SBD.Running || got.SBD.Stats == nil || got.SBD.Stats.Uptime != 42 {
		t.Fatalf("unexpected sbd: %+v", got.SBD)
	}
	if got.CPU != nil || got.Mem != nil || got.Dsk != nil || got.Net != nil || got.Sys != nil {
		t.Fatalf("unexpected unrequested fields populated: %+v", got)
	}
}
