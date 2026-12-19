package service

import (
	"encoding/json"
	"github.com/alireza0/s-ui/database"
	"github.com/alireza0/s-ui/database/model"
	"github.com/alireza0/s-ui/internal/fleet"
	"path/filepath"
	"testing"
)

func TestHandoffAccounting(t *testing.T) {
	lifecycleService(t)
	old := runtimeMode
	defer func() { runtimeMode = old }()
	svc := InitRuntime("controller", nil)
	db := database.GetDB()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	root := t.TempDir()
	dir, lock := filepath.Join(root, "handoff"), filepath.Join(root, "lock")
	must(db.Create(&model.Inbound{Type: "hysteria2", Tag: "hy", Options: json.RawMessage(`{"listen_port":443}`)}).Error)
	must(db.Create(&model.Client{Name: "alice", Enable: true, Volume: 100, Up: 12, Inbounds: json.RawMessage("[1]"), Config: json.RawMessage(`{"hysteria2":{"name":"alice","password":"original"}}`)}).Error)
	pre, err := LocalNodeStatus(db)
	must(err)
	if pre.Mode != "controller" || pre.Handoff || len(pre.Inbounds) != 1 || pre.Inbounds[0].Tag != "hy" {
		t.Fatalf("unexpected pre-handoff local status: %+v", pre)
	}
	must(BeginHandoff(db, dir, lock))
	var b fleet.LocalBundle
	must(fleet.ReadState(dir, "bundle.json", &b))
	if _, err := svc.Save("config", "edit", []byte("{}"), "", "test", "localhost"); err == nil {
		t.Fatal("template edit accepted")
	}
	r := fleet.Report{Epoch: b.Epoch}
	if _, err := SyncLocal(db, "incorrect", r); err == nil {
		t.Fatal("bad token accepted")
	}
	reply, err := SyncLocal(db, b.Token, r)
	must(err)
	if len(reply.Local["hy"]) != 1 || reply.Local["hy"][0].Password != "original" {
		t.Fatal("credential drift")
	}
	r.Applied = reply.Revision
	r.Usage = fleet.Usage{1: {Up: 60, Down: 30}}
	for range 2 {
		reply, err = SyncLocal(db, b.Token, r)
		must(err)
		if len(reply.Local["hy"]) != 0 || reply.Revision == r.Applied || reply.Receipt != (fleet.Ledger{Epoch: b.Epoch, Totals: r.Usage}).Receipt() {
			t.Fatal("depleted grant or receipt")
		}
	}
	during, err := LocalNodeStatus(db)
	must(err)
	if !during.Handoff || during.Epoch != b.Epoch || !during.Running || during.Up != 60 || during.Down != 30 {
		t.Fatalf("unexpected handoff local status: %+v", during)
	}
	for _, bad := range []fleet.Usage{nil, {1: {Up: 59, Down: 31}}, {1: {Up: 61, Down: 31}, 2: {Up: 1}}} {
		r.Usage = bad
		if _, err := SyncLocal(db, b.Token, r); err == nil {
			t.Fatal("invalid ledger accepted")
		}
	}
	final := fleet.Ledger{Epoch: b.Epoch, Totals: fleet.Usage{1: {Up: 65, Down: 31}}}
	must(fleet.WriteState(dir, "sealed.json", final))
	must(ReturnHandoff(db, dir, lock))
	must(ReturnHandoff(db, dir, lock))
	var client model.Client
	must(db.First(&client).Error)
	if client.Up != 77 || client.Down != 31 {
		t.Fatal(client.Up, client.Down)
	}
	must(BeginHandoff(db, filepath.Join(root, "next"), lock))
	if ReturnHandoff(db, dir, lock) == nil {
		t.Fatal("stale seal closed new epoch")
	}
}
