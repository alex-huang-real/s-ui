package service

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/alireza0/s-ui/database"
	"github.com/alireza0/s-ui/database/model"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestAccessMigration(t *testing.T) {
	lifecycleService(t)
	db := database.GetDB()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	state := func() model.AccessEvent { s, e := AccessState(db); must(e); return s }
	for i, name := range []string{"alice", "bob"} {
		c := model.Client{Name: name, Enable: i == 0, Up: 15, Down: 9, Inbounds: json.RawMessage("[]"), Links: json.RawMessage(`[{"type":"external","uri":"keep"}]`), SubToken: name, Config: json.RawMessage(fmt.Sprintf(`{"vless":{"uuid":"old","name":"%s"},"hysteria2":{"password":"historical","name":"%s"}}`, name, name))}
		must(db.Create(&c).Error)
	}
	spec, _ := json.Marshal(NodeSpec{Name: "NTT", Enabled: true, SNI: "example.com", Host: "node.example.com", RealityPort: 443, HYPort: 443, RealityClients: []uint{1}, HYClients: []uint{2}})
	n := model.RemoteNode{Name: "NTT", Seed: "old", TokenHash: "old-hash", Generation: 5, Usage: "{}", Health: "{}", Spec: string(spec)}
	must(db.Create(&n).Error)
	node := func() model.RemoteNode { var v model.RemoteNode; must(db.First(&v).Error); return v }
	client := func() model.Client { var c model.Client; must(db.First(&c).Error); return c }
	save := func(act, raw string) error {
		return db.Transaction(func(tx *gorm.DB) error {
			_, err := new(ClientService).Save(tx, act, json.RawMessage(raw), "localhost")
			return err
		})
	}
	run := func(a string) { t.Helper(); must(SwitchAccess(db, a)) }
	if SwitchAccess(db, "write") == nil {
		t.Fatal("skipped migration")
	}
	run("shadow")
	st := state()
	run("shadow")
	if st != state() {
		t.Fatal("non-idempotent")
	}
	run("check")
	run("read")
	run("write")
	validate, e := AccessImportValidator(db)
	must(e)
	must(validate(db))
	if _, e = database.GetDb("access_grants"); e == nil {
		t.Fatal("split projection exported")
	}
	raw, e := database.GetDb("stats")
	must(e)
	path := filepath.Join(t.TempDir(), "snapshot.db")
	must(os.WriteFile(path, raw, 0600))
	replica, e := gorm.Open(sqlite.Open(path))
	must(e)
	pool, e := replica.DB()
	must(e)
	defer pool.Close()
	must(validate(replica))
	must(SwitchAccess(replica, "rollback"))
	if validate(replica) == nil {
		t.Fatal("restore implicitly switched stage")
	}
	if n != node() {
		t.Fatal("remote row changed")
	}
	cat, e := AccessCatalog(db)
	must(e)
	if !reflect.DeepEqual(cat.Selected, map[uint][]string{1: {"remote:1:reality"}, 2: {"remote:1:hysteria2"}}) {
		t.Fatal(cat.Selected)
	}
	before := client()
	cfg, pub, e := Desired(n, []model.Client{before}, 1)
	must(e)
	mapped := node()
	must(ProjectRemote(db, &mapped))
	after, _, e := Desired(mapped, []model.Client{before}, 1)
	must(e)
	if cfg.Revision() != after.Revision() {
		t.Fatal("revision drift")
	}
	published, _ := json.Marshal(pub)
	must(db.Model(&n).Update("published", string(published)).Error)
	c := client()
	must(WithRemoteLinks(&c))
	var links []PublishedLink
	must(json.Unmarshal(c.Links, &links))
	if len(links) != 2 {
		t.Fatal("publication missing")
	}
	edit := func(version uint64, key string) string {
		return fmt.Sprintf(`{"id":1,"name":"alice","enable":true,"config":%s,"links":[{"type":"external","uri":"keep"}],"grantVersion":%d,"grantKeys":["%s"]}`, before.Config, version, key)
	}
	if save("edit", edit(cat.Version, "remote:2:reality")) == nil {
		t.Fatal("orphan accepted")
	}
	must(save("edit", edit(cat.Version, "remote:1:hysteria2")))
	if save("edit", edit(cat.Version, "remote:1:reality")) == nil {
		t.Fatal("stale edit")
	}
	c = client()
	if c.Up != 15 || c.Down != 9 || c.TotalUp != 0 || c.TotalDown != 0 {
		t.Fatal("implicit reset")
	}
	if string(c.Config) != string(before.Config) {
		t.Fatal("metadata edit changed credential bytes")
	}
	must(WithRemoteLinks(&c))
	must(json.Unmarshal(c.Links, &links))
	if len(links) != 1 || links[0].URI != "keep" {
		t.Fatal("revocation or pending publication")
	}
	cur := node()
	if cur.Generation != 6 || cur.Seed != n.Seed || cur.Usage != n.Usage || cur.TokenHash != n.TokenHash || client().SubToken != before.SubToken {
		t.Fatal("state drift")
	}
	reset := edit(state().ID, "remote:1:hysteria2")
	must(save("edit", reset[:len(reset)-1]+`,"resetUsage":true}`))
	if x := client(); x.Up != 0 || x.Down != 0 || x.TotalUp != 15 || x.TotalDown != 9 {
		t.Fatal("explicit reset")
	}
	run("check")
	newRow := func(name, key string) string {
		return fmt.Sprintf(`{"name":"%s","enable":true,"config":{"hysteria2":{"name":"%s","password":"pass"}},"links":[],"grantVersion":%d,"grantKeys":["%s"]}`, name, name, state().ID, key)
	}
	if save("addbulk", "["+newRow("c", "remote:1:hysteria2")+","+newRow("d", "invalid")+"]") == nil {
		t.Fatal("partial bulk")
	}
	must(save("addbulk", "["+newRow("c", "remote:1:hysteria2")+","+newRow("d", "remote:1:hysteria2")+"]"))
	bulk := fmt.Sprintf(`[{"id":3,"name":"c","enable":true,"grantVersion":%d,"grantKeys":[]},{"id":4,"name":"d","enable":true,"grantVersion":%d,"grantChoices":[{"serverKey":"remote:1","protocol":"hysteria2"}]}]`, state().ID, state().ID)
	must(save("editbulk", bulk))
	updated, e := AccessCatalog(db)
	must(e)
	if len(updated.Selected[3]) != 0 || len(updated.Selected[4]) != 1 {
		t.Fatal("batch grant projection")
	}
	must(save("delbulk", "[3,4]"))
	run("check")
	must(db.Where("client_id=?", 1).Delete(&model.AccessGrant{}).Error)
	if validate(db) == nil {
		t.Fatal("import accepted a divergent graph")
	}
	if SwitchAccess(db, "rollback") == nil {
		t.Fatal("rollback hid drift")
	}
	must(db.Create(&model.AccessGrant{ClientID: 1, RouteKey: "remote:1:hysteria2"}).Error)
	run("rollback")
	var old NodeSpec
	must(json.Unmarshal([]byte(node().Spec), &old))
	if len(old.RealityClients) != 0 || !reflect.DeepEqual(old.HYClients, []uint{2, 1}) {
		t.Fatal("incorrect legacy projection")
	}
}
func TestAccessLocal(t *testing.T) {
	lifecycleService(t)
	db := database.GetDB()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	c := model.Client{Name: "a", Enable: true, Inbounds: json.RawMessage("[2,1]"), Config: json.RawMessage(`{"vless":{"name":"a","uuid":"old"}}`), Links: json.RawMessage(`[{"type":"local","remark":"a"},{"type":"local","remark":"b"},{"type":"external","uri":"keep"}]`)}
	must(db.Create(&c).Error)
	if SwitchAccess(db, "shadow") == nil {
		t.Fatal("orphan")
	}
	for _, tag := range []string{"a", "b"} {
		must(db.Create(&model.Inbound{Type: "vless", Tag: tag, Options: json.RawMessage("{}")}).Error)
	}
	must(db.Model(&model.Inbound{}).Where("id=2").Update("enable", false).Error)
	for _, step := range []string{"shadow", "read", "write"} {
		must(SwitchAccess(db, step))
	}
	g, e := storedGraph(db)
	must(e)
	if _, e = g.resolve([]routeChoice{{ServerKey: "local", Protocol: "vless"}}); e == nil {
		t.Fatal("ambiguous route expanded")
	}
	if _, e = g.resolve([]routeChoice{{ServerKey: "local", Protocol: "hysteria2"}}); e == nil {
		t.Fatal("unknown protocol accepted")
	}
	must(WithRemoteLinks(&c))
	if string(c.Inbounds) != "[1]" || string(c.Links) != `[{"type":"local","remark":"a"},{"type":"external","uri":"keep"}]` {
		t.Fatal(string(c.Inbounds), string(c.Links))
	}
	cat, e := AccessCatalog(db)
	must(e)
	if !reflect.DeepEqual(cat.Selected[c.Id], []string{"local:2", "local:1"}) {
		t.Fatal("disabled grant lost")
	}
	must(db.Model(&model.Client{}).Where("id=1").Update("volume", 1).Update("up", 1).Error)
	must(WithRemoteLinks(&c))
	if string(c.Inbounds) != "[]" || string(c.Links) != `[{"type":"external","uri":"keep"}]` {
		t.Fatal("quota")
	}
}
