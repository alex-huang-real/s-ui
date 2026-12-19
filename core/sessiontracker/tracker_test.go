package sessiontracker

import (
	"net"
	"testing"

	"github.com/sagernet/sing-box/adapter"
	M "github.com/sagernet/sing/common/metadata"
)

type testOutbound struct {
	adapter.Outbound
	tag string
}

func (o *testOutbound) Tag() string { return o.tag }

func TestSnapshotIsNonDestructiveAndTracksAllDimensions(t *testing.T) {
	tracker := New()
	client, server := net.Pipe()
	defer client.Close()
	metadata := adapter.InboundContext{
		Inbound:     "in-vless",
		User:        "alice",
		Source:      M.ParseSocksaddr("10.0.0.1:1234"),
		Destination: M.ParseSocksaddr("example.com:443"),
	}
	tracked := tracker.RoutedConnection(t.Context(), server, metadata, nil, &testOutbound{tag: "direct"})

	go func() {
		_, _ = client.Write([]byte("hello"))
	}()
	buf := make([]byte, 5)
	if _, err := tracked.Read(buf); err != nil {
		t.Fatal(err)
	}

	// First and second snapshots must return identical cumulative totals.
	for i := 0; i < 2; i++ {
		snap := tracker.Snapshot()
		if snap.Inbounds["in-vless"] != (Bytes{Up: 5, Down: 0}) {
			t.Fatalf("snapshot %d inbound mismatch: %+v", i, snap.Inbounds)
		}
		if snap.Outbounds["direct"] != (Bytes{Up: 5, Down: 0}) {
			t.Fatalf("snapshot %d outbound mismatch: %+v", i, snap.Outbounds)
		}
		if snap.Users["alice"] != (Bytes{Up: 5, Down: 0}) {
			t.Fatalf("snapshot %d user mismatch: %+v", i, snap.Users)
		}
	}

	// Drain still returns the traffic and resets the counters.
	drained := tracker.Drain()
	if len(drained) != 3 {
		t.Fatalf("expected 3 drained entries, got %d: %+v", len(drained), drained)
	}
	if snap := tracker.Snapshot(); snap.Users["alice"] != (Bytes{}) {
		t.Fatalf("expected reset after drain, got %+v", snap.Users)
	}
	_ = tracked.Close()
}
