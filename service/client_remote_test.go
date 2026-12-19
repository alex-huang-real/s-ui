package service

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/alireza0/s-ui/database/model"
	"gorm.io/gorm"
)

func TestClientRemoteAccess(t *testing.T) {
	db := clientTestDB(t)
	c := createClient(t, db, &model.Client{Name: "alice", Enable: true, SubToken: "original", Up: 100, Links: json.RawMessage(`[{"type":"external","uri":"test"}]`)})
	createClient(t, db, &model.Client{Name: "bob", Enable: true})
	original := reload(t, db, c.Id)
	for i, name := range []string{"NTT", "spare"} {
		spec, _ := json.Marshal(NodeSpec{Name: name, Host: "node.example.org", SNI: "www.example.org", Enabled: i == 0, RealityPort: 443, HYPort: 443, RealityClients: []uint{1, 2}, HYClients: []uint{1}})
		if err := db.Create(&model.RemoteNode{Name: name, Spec: string(spec), TokenHash: name, Seed: name, Generation: 1}).Error; err != nil {
			t.Fatal(err)
		}
	}
	check := func(id uint, g uint64, reality, hy []uint) {
		t.Helper()
		var n model.RemoteNode
		if err := db.First(&n, id).Error; err != nil {
			t.Fatal(err)
		}
		var spec NodeSpec
		if json.Unmarshal([]byte(n.Spec), &spec) != nil || n.Generation != g || !reflect.DeepEqual(spec.RealityClients, reality) || !reflect.DeepEqual(spec.HYClients, hy) {
			t.Fatalf("unexpected assignments %d: %s", n.Generation, n.Spec)
		}
	}
	save := func(act, body string) error {
		var svc ClientService
		return db.Transaction(func(tx *gorm.DB) error {
			_, err := svc.Save(tx, act, json.RawMessage(body), "localhost")
			return err
		})
	}
	if err := save("edit", `{"id":1,"remoteOnly":true,"remoteAccess":[{"id":1,"generation":1,"hy2":false}]}`); err != nil {
		t.Fatal(err)
	}
	check(1, 2, []uint{1, 2}, []uint{})
	check(2, 1, []uint{1, 2}, []uint{1})
	if !reflect.DeepEqual(reload(t, db, 1), original) {
		t.Fatal("remote-only edit changed client")
	}
	if err := save("edit", `{"id":1,"name":"changed","inbounds":[],"links":[],"config":{},"remoteAccess":[{"id":2,"generation":1,"reality":false},{"id":1,"generation":1,"hy2":true}]}`); err == nil {
		t.Fatal("stale edit accepted")
	}
	check(2, 1, []uint{1, 2}, []uint{1})
	if !reflect.DeepEqual(reload(t, db, 1), original) {
		t.Fatal("partial client save")
	}
	if err := save("new", `{"name":"carol","enable":true,"inbounds":[],"links":[],"config":{},"remoteAccess":[{"id":1,"generation":2,"hy2":true}]}`); err != nil {
		t.Fatal(err)
	}
	check(1, 3, []uint{1, 2}, []uint{3})
	if err := save("edit", `{"id":3,"name":"carol","enable":true,"inbounds":[],"links":[],"config":{}}`); err != nil {
		t.Fatal(err)
	}
	check(1, 3, []uint{1, 2}, []uint{3})
	if err := save("del", "3"); err != nil {
		t.Fatal(err)
	}
	check(1, 4, []uint{1, 2}, []uint{})
	if err := save("delbulk", "[1,2]"); err != nil {
		t.Fatal(err)
	}
	check(1, 5, []uint{}, []uint{})
	check(2, 2, []uint{}, []uint{})
}
