package api

import (
	"encoding/base64"
	"encoding/json"
	"github.com/alireza0/s-ui/database"
	"github.com/alireza0/s-ui/database/model"
	"github.com/alireza0/s-ui/internal/fleet"
	"github.com/alireza0/s-ui/sub"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRemoteLifecycle(t *testing.T) {
	e := loginEngine(t)
	sub.NewSubHandler(e.Group("/sub"))
	e.POST("/agent/sync", AgentSync)
	var cookie *http.Cookie
	request := func(path, body, bearer string) *httptest.ResponseRecorder {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("X-Requested-With", "XMLHttpRequest")
		r.Header.Set("Content-Type", "application/json")
		if path == "/api/login" {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		if bearer != "" {
			r.Header.Set("Authorization", "Bearer "+bearer)
		} else if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		e.ServeHTTP(w, r)
		return w
	}
	db := database.GetDB()
	for _, n := range []string{"alice", "bob"} {
		cl := model.Client{Name: n, Enable: true, Config: json.RawMessage("{}"), Inbounds: json.RawMessage("[]"), Links: json.RawMessage(`[{"type":"local","remark":"local","uri":"original-link"}]`), SubToken: n + "-secret"}
		if err := db.Create(&cl).Error; err != nil {
			t.Fatal(err)
		}
	}
	spec := `"Name":"test","Host":"example.org","SNI":"www.example.org","RealityPort":47867,"HYPort":443,"RealityClients":[1],"HYClients":[1]`
	create := "{" + spec + `,"Action":"save","Enabled":true}`
	if request("/api/nodes", create, "").Code != 401 {
		t.Fatal("anonymous save")
	}
	cookie = findSessionCookie(t, request("/api/login", "user=admin&pass=admin", "").Result())
	save := func(body string) string {
		t.Helper()
		r := request("/api/nodes", body, "")
		var result struct {
			Success bool
			Obj     struct{ Token string }
		}
		if json.Unmarshal(r.Body.Bytes(), &result) != nil || !result.Success {
			t.Fatalf("save: %s", r.Body.String())
		}
		return result.Obj.Token
	}
	token := save(create)
	if len(token) != 43 || request("/agent/sync", "{}", strings.Repeat("a", 43)).Code != 401 {
		t.Fatal("authentication")
	}
	if request("/api/nodes", "", token).Code != 401 {
		t.Fatal("agent has admin access")
	}
	const path = "/sub/alice?token=alice-secret"
	sync := func(report fleet.Report) fleet.Response {
		t.Helper()
		b, _ := json.Marshal(report)
		r := request("/agent/sync", string(b), token)
		var reply fleet.Response
		if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &reply) != nil {
			t.Fatalf("poll %d", r.Code)
		}
		return reply
	}
	want := sync(fleet.Report{})
	if want.Config == nil || len(want.Config.VLESS) != 1 || len(want.Config.HY2) != 1 {
		t.Fatal("unexpected assignments")
	}
	for _, rep := range []fleet.Report{{Applied: "stale"}, {Applied: want.Revision, Failure: "apply"}} {
		sync(rep)
		if strings.Contains(request(path+"&format=json", "", "").Body.String(), "remote-") {
			t.Fatal("unconfirmed links published")
		}
	}
	if sync(fleet.Report{Applied: want.Revision}).Config != nil {
		t.Fatal("replayed unchanged config")
	}
	for _, fmt := range []string{"&format=json", "&format=clash", ""} {
		r := request(path+fmt, "", "")
		body := r.Body.String()
		if fmt == "" {
			if b, err := base64.StdEncoding.DecodeString(body); err == nil {
				body = string(b)
			}
			if !strings.Contains(body, "original-link") {
				t.Fatal("lost local link")
			}
		}
		if !strings.Contains(body, want.Config.VLESS[0].Password) || !strings.Contains(body, want.Config.HY2[0].Password) || strings.Contains(body, want.Config.PrivateKey) {
			t.Fatalf("bad subscription format %q, HTTP %d", fmt, r.Code)
		}
	}
	if request("/sub/alice?token=wrong", "", "").Code != 404 || strings.Contains(request("/sub/bob?token=bob-secret&format=json", "", "").Body.String(), "remote-") {
		t.Fatal("cross-user exposure")
	}
	if strings.Contains(request("/api/nodes", "", "").Body.String(), token) {
		t.Fatal("token visible in list")
	}
	rep := fleet.Report{Applied: want.Revision, Health: &fleet.Health{Running: true, StatsOK: true, ProbeMS: 52}, Usage: fleet.Usage{1: {Up: 5, Down: 7}, 2: {Up: 900}}}
	sync(rep)
	sync(rep)
	rep.Usage[1] = fleet.Bytes{Up: 2}
	sync(rep)
	var alice, bob model.Client
	if db.First(&alice, 1).Error != nil || db.First(&bob, 2).Error != nil || alice.Up != 5 || alice.Down != 7 || bob.Up != 0 {
		t.Fatal("duplicate, stale or unauthorized traffic")
	}
	if !strings.Contains(request("/api/nodes", "", "").Body.String(), `"ProbeMS":52`) {
		t.Fatal("missing health")
	}
	if err := db.Model(&model.Client{}).Where("id=1").Update("volume", 13).Error; err != nil {
		t.Fatal(err)
	}
	rep.Usage[1] = fleet.Bytes{Up: 6, Down: 7}
	drained := sync(rep)
	if drained.Config == nil || !drained.Config.Empty() {
		t.Fatal("user not removed")
	}
	if err := db.Model(&model.Client{}).Where("id=1").Updates(map[string]any{"up": 0, "down": 0, "enable": false}).Error; err != nil {
		t.Fatal(err)
	}
	if d := sync(rep); d.Config == nil || !d.Config.Empty() {
		t.Fatal("disabled user restored")
	}
	var reset model.Client
	if db.First(&reset, 1).Error != nil || reset.Up != 0 || reset.Down != 0 {
		t.Fatal("recharged after reset")
	}
	old := token
	token = save(`{"Action":"rotate","ID":1,"Generation":1}`)
	if request("/agent/sync", "{}", old).Code != 401 {
		t.Fatal("old token still works")
	}
	save("{" + spec + `,"Action":"save","Enabled":false,"ID":1,"Generation":2}`)
	del := `{"Action":"delete","ID":1,"Generation":3}`
	if strings.Contains(request("/api/nodes", del, "").Body.String(), `"success":true`) {
		t.Fatal("deleted before drain")
	}
	sync(fleet.Report{Applied: drained.Revision})
	save(del)
	if request("/agent/sync", "{}", token).Code != 401 {
		t.Fatal("deleted node can poll")
	}
}
