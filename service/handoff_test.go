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

func TestRemoteInboundsIgnoredByLocalConfigAndHandoff(t *testing.T) {
	lifecycleService(t)
	old := runtimeMode
	defer func() { runtimeMode = old }()
	InitRuntime("controller", nil)
	db := database.GetDB()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	root := t.TempDir()
	dir, lock := filepath.Join(root, "handoff"), filepath.Join(root, "lock")
	must(db.Create(&model.Inbound{Type: "hysteria2", Tag: "local-hy", Enable: true, Options: json.RawMessage(`{"listen_port":443}`)}).Error)
	must(BeginHandoff(db, dir, lock))

	// Simulate fleet v2 projecting a remote node's inbound into the shared inbounds table.
	must(db.Create(&model.Inbound{NodeId: 1, Type: "vless", Tag: "remote-1-NTT-reality", Enable: true, Options: json.RawMessage(`{"listen_port":8443}`)}).Error)
	must(db.Create(&model.Inbound{NodeId: 1, Type: "hysteria2", Tag: "remote-1-NTT-hy2", Enable: true, Options: json.RawMessage(`{"listen_port":8444}`)}).Error)

	// GetAllConfig must only include local (node_id = 0) inbounds.
	cfgs, err := (&InboundService{}).GetAllConfig(db)
	must(err)
	if len(cfgs) != 1 {
		t.Fatalf("expected 1 local inbound in GetAllConfig, got %d: %s", len(cfgs), cfgs)
	}

	// LocalNodeStatus must only count/list local inbounds.
	st, err := LocalNodeStatus(db)
	must(err)
	if len(st.Inbounds) != 1 || st.Inbounds[0].Tag != "local-hy" {
		t.Fatalf("expected only local-hy in LocalNodeStatus, got %+v", st.Inbounds)
	}
	if st.Failure != "" {
		t.Fatalf("unexpected LocalNodeStatus failure: %s", st.Failure)
	}

	// SyncLocal must still succeed without reporting "local template changed".
	var b fleet.LocalBundle
	must(fleet.ReadState(dir, "bundle.json", &b))
	if _, err := SyncLocal(db, b.Token, fleet.Report{Epoch: b.Epoch}); err != nil {
		t.Fatalf("SyncLocal failed after remote inbound inserted: %v", err)
	}

	// Saving a remote inbound (node_id > 0) must be allowed during handoff,
	// while saving a local inbound (node_id = 0) stays locked.
	svc := InitRuntime("controller", nil)
	if _, err := svc.Save("inbounds", "edit", json.RawMessage(`{"id":1,"node_id":0,"type":"hysteria2","tag":"local-hy","enable":true,"listen_port":443}`), "", "test", "localhost"); err == nil {
		t.Fatal("local inbound edit must remain locked during handoff")
	}
	if _, err := svc.Save("inbounds", "edit", json.RawMessage(`{"id":2,"node_id":1,"type":"vless","tag":"remote-1-NTT-reality","enable":true,"listen_port":8443}`), "", "test", "localhost"); err != nil {
		t.Fatalf("remote inbound edit must be allowed during handoff: %v", err)
	}
}
