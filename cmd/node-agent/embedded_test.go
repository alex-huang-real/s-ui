package main

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/alireza0/s-ui/core/sessiontracker"
	"github.com/alireza0/s-ui/internal/fleet"
	api "github.com/sagernet/sing-box/experimental/v2rayapi"
)

func TestEmbeddedOfflineRecovery(t *testing.T) {
	// A busy statistics address must not prevent loading an external-mode file.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	dir := t.TempDir()
	path := filepath.Join(dir, "active.json")
	data := []byte(`{"experimental":{"v2ray_api":{"listen":"` + l.Addr().String() + `","stats":{"enabled":true,"users":["client-1"]}}}}`)
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err = fleet.WriteState(dir, "usage.json", fleet.Usage{1: {Up: 123, Down: 45}}); err != nil {
		t.Fatal(err)
	}
	totals, err := readUsage(dir)
	if err != nil {
		t.Fatal(err)
	}
	m := &monitor{totals: totals}
	e := &embedded{}
	defer e.stop()
	for i := 1; i <= 2; i++ {
		if err = e.start(path); err != nil {
			t.Fatal(err)
		}
		if err = e.sample(context.Background(), m, dir); err != nil || m.generation != i || m.totals[1].Up != 123 {
			t.Fatal(err, m)
		}
		if err = e.stop(); err != nil {
			t.Fatal(err)
		}
		if err = e.sample(context.Background(), m, dir); err == nil {
			t.Fatal("stopped runtime returned a valid sample")
		}
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(data, got) {
		t.Fatal("rewrote external config", err)
	}
	// Embedded runtime uses sessiontracker and does not require experimental.v2ray_api.
	if err = os.WriteFile(path, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = e.check(path); err != nil {
		t.Fatalf("expected empty config without v2ray_api to pass check: %v", err)
	}
	if err = os.WriteFile(path, []byte("{invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if e.check(path) == nil {
		t.Fatal("accepted invalid configuration")
	}
}

func TestLedgerRetryAndGeneration(t *testing.T) {
	dir := t.TempDir()
	m := &monitor{identities: map[string]uint{"alice": 7}}
	reply := &api.QueryStatsResponse{Stat: []*api.Stat{{Name: "user>>>alice>>>traffic>>>uplink", Value: 9}}}
	if err := m.record(filepath.Join(dir, "absent"), 1, reply); err == nil || m.totals[7].Up != 0 {
		t.Fatal("advanced counter after failed write")
	}
	for _, generation := range []int{1, 1, 2} {
		if err := m.record(dir, generation, reply); err != nil {
			t.Fatal(err)
		}
	}
	u, err := readUsage(dir)
	if err != nil || u[7].Up != 18 {
		t.Fatal(err, u)
	}
}

func TestRecordSnapshotIdentitiesAndRemote(t *testing.T) {
	dir := t.TempDir()
	m := &monitor{identities: map[string]uint{"alice": 7}}
	snap := sessiontracker.Snapshot{
		Inbounds:  map[string]sessiontracker.Bytes{"in": {Up: 100, Down: 200}},
		Outbounds: map[string]sessiontracker.Bytes{"direct": {Up: 100, Down: 200}},
		Users:     map[string]sessiontracker.Bytes{"alice": {Up: 9, Down: 4}},
	}
	for _, gen := range []int{1, 1, 2} {
		if err := m.recordSnapshot(dir, gen, snap); err != nil {
			t.Fatal(err)
		}
	}
	u, err := readUsage(dir)
	if err != nil || u[7] != (fleet.Bytes{Up: 18, Down: 8}) {
		t.Fatalf("unexpected handoff usage: %v %+v", err, u)
	}
	// Unknown user in handoff mode must be rejected.
	if err := m.recordSnapshot(dir, 2, sessiontracker.Snapshot{Users: map[string]sessiontracker.Bytes{"bob": {Up: 1}}}); err == nil {
		t.Fatal("expected unmapped local counter error")
	}

	remoteDir := t.TempDir()
	rm := &monitor{}
	rsnap := sessiontracker.Snapshot{
		Users: map[string]sessiontracker.Bytes{
			"client-12":    {Up: 5, Down: 6},
			"client-12xyz": {Up: 99, Down: 99},
			"other":        {Up: 1, Down: 2},
		},
	}
	if err := rm.recordSnapshot(remoteDir, 1, rsnap); err != nil {
		t.Fatal(err)
	}
	ru, err := readUsage(remoteDir)
	if err != nil || ru[12] != (fleet.Bytes{Up: 5, Down: 6}) || len(ru) != 1 {
		t.Fatalf("unexpected remote usage: %v %+v", err, ru)
	}
}
