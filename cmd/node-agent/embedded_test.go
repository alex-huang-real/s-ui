package main

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"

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
	if err = os.WriteFile(path, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if e.check(path) == nil {
		t.Fatal("accepted unmetered configuration")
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
