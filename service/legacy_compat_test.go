package service

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/alireza0/s-ui/database/model"
)

func TestLegacyEditUsageIntent(t *testing.T) {
	for _, act := range []string{"edit", "editbulk"} {
		for _, tc := range []struct {
			name, fields string
			reset        bool
		}{
			{"omitted", "", false},
			{"stale zero", `,"up":0,"down":0`, false},
			{"stale values", `,"up":15,"down":42,"resetUsage":false`, false},
			{"explicit", `,"up":100,"down":999,"resetUsage":true`, true},
		} {
			t.Run(act+"/"+tc.name, func(t *testing.T) {
				db := clientTestDB(t)
				c := createClient(t, db, &model.Client{Name: "alice", Enable: true, Up: 321, Down: 567, TotalUp: 1000, TotalDown: 2000})
				raw := fmt.Sprintf(`{"id":%d,"name":"alice","remark":"changed","enable":true,"totalUp":999,"totalDown":888,"inbounds":[],"config":{},"links":[]%s}`, c.Id, tc.fields)
				if act == "editbulk" {
					raw = "[" + raw + "]"
				}
				if _, err := new(ClientService).Save(db, act, json.RawMessage(raw), "localhost"); err != nil {
					t.Fatal(err)
				}
				got := reload(t, db, c.Id)
				want := [4]int64{321, 567, 1000, 2000}
				if tc.reset {
					want = [4]int64{0, 0, 1321, 2567}
				}
				if counters := [4]int64{got.Up, got.Down, got.TotalUp, got.TotalDown}; counters != want || got.Remark != "changed" {
					t.Fatalf("got %v want %v", counters, want)
				}
			})
		}
	}
}

func TestLegacyBackupPreflight(t *testing.T) {
	live := clientTestDB(t)
	check, err := AccessImportValidator(live)
	if err != nil {
		t.Fatal(err)
	}
	candidate := clientTestDB(t)
	c := createClient(t, candidate, &model.Client{Name: "remote", Enable: true})
	spec, _ := json.Marshal(NodeSpec{Name: "NTT", Enabled: true, Host: "node.example.org", SNI: "www.example.org", RealityPort: 443, HYPort: 443, HYClients: []uint{c.Id}})
	n := model.RemoteNode{Name: "NTT", Spec: string(spec), Seed: "fixture", TokenHash: "fixture"}
	if err = candidate.Create(&n).Error; err != nil {
		t.Fatal(err)
	}
	if _, pub, e := Desired(n, []model.Client{*c}, 1); e != nil || len(pub[c.Id]) != 1 {
		t.Fatal("fixture is not legacy compatible")
	}
	if err = check(candidate); err != nil {
		t.Fatal(err)
	}
	if err = SwitchAccess(candidate, "shadow"); err == nil {
		t.Fatal("strict migration allowed absent local credential")
	}
	if err = candidate.Model(c).UpdateColumn("config", []byte(`{"hysteria2":123}`)).Error; err != nil {
		t.Fatal(err)
	}
	if check(candidate) == nil {
		t.Fatal("accepted malformed credential")
	}
	if err = candidate.Model(c).UpdateColumn("config", []byte("{}")).Error; err != nil {
		t.Fatal(err)
	}
	if err = candidate.AutoMigrate(&LocalHandoff{}); err != nil {
		t.Fatal(err)
	}
	if err = candidate.Create(&LocalHandoff{ID: 1}).Error; err != nil {
		t.Fatal(err)
	}
	if check(candidate) == nil {
		t.Fatal("accepted an open owner")
	}
}

func TestLegacyBulkResetScope(t *testing.T) {
	db := clientTestDB(t)
	a := createClient(t, db, &model.Client{Name: "alice", Up: 100})
	b := createClient(t, db, &model.Client{Name: "bob", Up: 200})
	row := func(c *model.Client, reset bool) string {
		return fmt.Sprintf(`{"id":%d,"name":%q,"inbounds":[],"config":{},"links":[],"resetUsage":%t}`, c.Id, c.Name, reset)
	}
	save := func(left, right string) error {
		_, err := new(ClientService).Save(db, "editbulk", json.RawMessage("["+left+","+right+"]"), "localhost")
		return err
	}
	if save(row(a, true), row(a, false)) == nil || reload(t, db, a.Id).Up != 100 {
		t.Fatal("duplicate edits must fail atomically")
	}
	if err := save(row(a, true), row(b, false)); err != nil {
		t.Fatal(err)
	}
	first, second := reload(t, db, a.Id), reload(t, db, b.Id)
	if first.Up != 0 || first.TotalUp != 100 || second.Up != 200 || second.TotalUp != 0 {
		t.Fatal("reset escaped its selected row")
	}
}
