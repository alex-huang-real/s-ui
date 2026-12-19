package main

import (
	"context"
	"errors"
	"github.com/alireza0/s-ui/internal/fleet"
	api "github.com/sagernet/sing-box/experimental/v2rayapi"
	"os"
	"testing"
)

func TestHistoricalCounterAliases(t *testing.T) {
	dir := t.TempDir()
	m := monitor{identities: map[string]uint{"legacy": 4, "hy": 4}}
	r := &api.QueryStatsResponse{Stat: []*api.Stat{
		{Name: "user>>>legacy>>>traffic>>>uplink", Value: 12},
		{Name: "user>>>hy>>>traffic>>>uplink", Value: 20},
	}}
	if err := m.record(dir, 1, r); err != nil {
		t.Fatal(err)
	}
	if err := m.record(dir, 1, &api.QueryStatsResponse{}); err == nil {
		t.Fatal("missing snapshot reset baseline")
	}
	if err := m.record(dir, 1, r); err != nil || m.totals[4].Up != 32 {
		t.Fatal(err, m.totals)
	}
}

type unavailableStats struct{ fakeProcess }

func (*unavailableStats) sample(context.Context, *monitor, string) error {
	return errors.New("unavailable")
}

func TestUnavailableTailKeepsOldRuntime(t *testing.T) {
	p := &unavailableStats{}
	p.running = true
	a := agent{runtime: p, mon: &monitor{}, dir: t.TempDir()}
	if err := os.WriteFile(a.active(), []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.activate([]byte("new"), false); err == nil || p.stops != 0 {
		t.Fatal("stopped before final sample", err)
	}
	if err := a.activate(nil, true); err == nil || p.stops != 0 {
		t.Fatal("revoked before final sample", err)
	}
	data, err := os.ReadFile(a.active())
	if err != nil || string(data) != "old" {
		t.Fatal(err)
	}
}

func TestLedgerOverflow(t *testing.T) {
	m := monitor{totals: fleet.Usage{1: {Up: 1<<63 - 1}}}
	if err := m.accumulate(t.TempDir(), 1, fleet.Usage{1: {Up: 1}}); err == nil {
		t.Fatal("accepted ledger overflow")
	}
}
