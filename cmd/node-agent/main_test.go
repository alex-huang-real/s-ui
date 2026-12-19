package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/alireza0/s-ui/internal/fleet"
)

type fakeProcess struct {
	running, invalid, rejectCandidate, rejectRestore bool
	stops                                            int
}

func (p *fakeProcess) sample(context.Context, *monitor, string) error { return nil }
func (p *fakeProcess) healthy() bool                                  { return p.running }
func (p *fakeProcess) check(path string) error {
	if p.invalid {
		return errors.New("invalid")
	}
	_, err := os.Stat(path)
	return err
}
func (p *fakeProcess) start(path string) error {
	if (filepath.Base(path) == "candidate.json" && p.rejectCandidate) || (filepath.Base(path) == "active.json" && p.rejectRestore) {
		return errors.New("cannot start")
	}
	if _, err := os.Stat(path); err != nil {
		return err
	}
	p.running = true
	return nil
}
func (p *fakeProcess) stop() error { p.stops++; p.running = false; return nil }

func TestAgentLastKnownGood(t *testing.T) {
	p := &fakeProcess{}
	a := agent{dir: t.TempDir(), runtime: p}
	cfg := fleet.Config{SNI: "test.example.org", RealityPort: 47867, HYPort: 443, VLESS: []fleet.User{{Name: "a", Password: "test"}}}
	if err := a.apply(cfg); err != nil {
		t.Fatal(err)
	}
	if err := a.apply(cfg); err != nil || p.stops != 1 {
		t.Fatal("replaying active config interrupted process")
	}
	old, _ := os.ReadFile(a.active())
	cfg.RealityPort++
	p.invalid = true
	if a.apply(cfg) == nil || !p.running || p.stops != 1 {
		t.Fatal("invalid config interrupted the process")
	}
	p.invalid = false
	p.rejectCandidate = true
	if err := a.apply(cfg); err == nil || errors.Is(err, rollbackFailed) || !p.running {
		t.Fatal("rollback did not restore service")
	}
	b, err := os.ReadFile(a.active())
	if err != nil || string(b) != string(old) {
		t.Fatal("lost previous config")
	}
	p.rejectRestore = true
	if !errors.Is(a.apply(cfg), rollbackFailed) {
		t.Fatal("rollback failure hidden")
	}
	p.rejectRestore = false
	p.rejectCandidate = false
	if err := a.apply(cfg); err != nil {
		t.Fatal(err)
	}
	cfg.VLESS = nil
	if err := a.apply(cfg); err != nil || p.running {
		t.Fatal("did not stop on empty config")
	}
	if _, err := os.Stat(a.active()); !os.IsNotExist(err) {
		t.Fatal("disabled config would restart")
	}
}

func TestAgentSyncAndDisconnect(t *testing.T) {
	p := &fakeProcess{}
	cfg := fleet.Config{SNI: "s.example.org", RealityPort: 443, HYPort: 443, HY2: []fleet.User{{Name: "b", Password: "pw"}}}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			t.Error("missing auth")
		}
		var report fleet.Report
		if err := json.NewDecoder(r.Body).Decode(&report); err != nil {
			t.Error(err)
		}
		resp := fleet.Response{Revision: cfg.Revision()}
		if report.Applied != resp.Revision {
			resp.Config = &cfg
		}
		json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()
	a := agent{dir: t.TempDir(), runtime: p, cert: "cert", key: "key", http: server.Client(), endpoint: server.URL, token: "secret"}
	for range 2 {
		if err := a.sync(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if p.stops != 1 || a.report.Applied != cfg.Revision() {
		t.Fatal("non-idempotent sync")
	}
	server.Close()
	if a.sync(context.Background()) == nil || !p.running {
		t.Fatal("disconnect interrupted node")
	}
}
