package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"github.com/alireza0/s-ui/core"
	"github.com/alireza0/s-ui/database"
	"github.com/alireza0/s-ui/database/model"
	"github.com/alireza0/s-ui/internal/fleet"
	"github.com/alireza0/s-ui/service"
	"github.com/alireza0/s-ui/sub"
	"github.com/sagernet/sing-box/option"
	"gopkg.in/yaml.v3"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRemoteLifecycle(t *testing.T) {
	for _, mode := range []string{"legacy", "controller", "unified"} {
		t.Run(mode, func(t *testing.T) {
			var embedded *core.Core
			if mode == "legacy" {
				embedded = core.NewCore()
			}
			unified := mode == "unified"
			if unified {
				mode = "controller"
			}
			service.InitRuntime(mode, embedded)
			defer service.InitRuntime("legacy", nil)
			testRemoteLifecycle(t, unified)
		})
	}
}

func testRemoteLifecycle(t *testing.T, unified bool) {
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
		if unified {
			cl.Config = json.RawMessage(`{"vless":{"uuid":"original"},"hysteria2":{"password":"secret"}}`)
			cl.Links = json.RawMessage(`[{"type":"external","remark":"local","uri":"original-link"}]`)
		}
		if err := db.Create(&cl).Error; err != nil {
			t.Fatal(err)
		}
	}
	spec := `"Name":"test","Host":"example.org","SNI":"www.example.org","RealityPort":47867,"HYPort":443`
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
	if unified {
		for _, step := range []string{"shadow", "read", "write"} {
			if err := service.SwitchAccess(db, step); err != nil {
				t.Fatal(err)
			}
		}
	}
	token := save(create)
	var clientService service.ClientService
	if _, err := clientService.Save(db, "edit", json.RawMessage(`{"id":1,"remoteOnly":true,"remoteAccess":[{"id":1,"generation":1,"reality":true,"hy2":true}]}`), ""); err != nil {
		t.Fatal(err)
	}
	save("{" + spec + `,"Action":"save","Enabled":true,"ID":1,"Generation":2,"RealityClients":[],"HYClients":[]}`)
	if len(token) != 43 || request("/agent/sync", "{}", strings.Repeat("a", 43)).Code != 401 {
		t.Fatal("authentication")
	}
	if request("/api/nodes", "", token).Code != 401 {
		t.Fatal("agent has admin access")
	}
	const path = "/sub/alice?token=alice-secret"
	const policyPath = "/api/subscriptionPolicy"
	if request(policyPath, "", token).Code != 401 {
		t.Fatal("agent can read admin policy")
	}
	policy := service.SubscriptionPolicy{Enabled: true, Interval: 60, Tolerance: 80, URL: "https://example.org/check", Interrupt: true}
	setPolicy := func(enabled bool) {
		policy.Enabled = enabled
		b, _ := json.Marshal(policy)
		var reply struct {
			Success bool
			Obj     service.SubscriptionPolicy
		}
		if json.Unmarshal(request(policyPath, string(b), "").Body.Bytes(), &reply) != nil || !reply.Success || reply.Obj != policy {
			t.Fatal("policy save failed")
		}
	}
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
	if r := request("/agent/sync", `{"Protocol":99}`, token); r.Code != 400 {
		t.Fatalf("unknown protocol: %d", r.Code)
	}
	want := sync(fleet.Report{})
	if want.Protocol != 0 {
		t.Fatal("legacy report must retain legacy response")
	}
	current := sync(fleet.Report{Protocol: fleet.ProtocolVersion})
	if current.Protocol != fleet.ProtocolVersion || current.Revision != want.Revision {
		t.Fatal("negotiation changed the deployed revision")
	}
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
	plain := request(path, "", "").Body.String()
	if strings.Contains(request(path+"&format=clash", "", "").Body.String(), "type: fallback") {
		t.Fatal("policy default must be off")
	}
	setPolicy(true)
	var clash struct {
		Groups []struct {
			Name, Type, URL string
			Proxies         []string
			Interval        int
		} `yaml:"proxy-groups"`
	}
	body := request(path+"&format=clash", "", "").Body.Bytes()
	if yaml.Unmarshal(body, &clash) != nil || len(clash.Groups) < 3 || clash.Groups[0].Proxies[0] != "Failover" || clash.Groups[1].Type != "fallback" || len(clash.Groups[1].Proxies) != 2 || clash.Groups[1].URL != policy.URL || clash.Groups[1].Interval != 60 {
		t.Fatal("bad failover subscription")
	}
	var sb struct {
		Outbounds []struct {
			Default, Type, URL, Interval string
			Tolerance                    int
			Interrupt                    bool `json:"interrupt_exist_connections"`
			Outbounds                    []string
		}
	}
	rawJSON := request(path+"&format=json", "", "").Body.Bytes()
	ctx := core.Context(context.Background(), core.InboundRegistry(), core.OutboundRegistry(), core.EndpointRegistry(), core.DNSTransportRegistry(), core.ServiceRegistry(), core.CertificateProviderRegistry())
	var opts option.Options
	if err := opts.UnmarshalJSONContext(ctx, rawJSON); err != nil {
		t.Fatalf("sing-box parse: %v", err)
	}
	if json.Unmarshal(rawJSON, &sb) != nil || len(sb.Outbounds) < 2 || sb.Outbounds[0].Default != "auto" {
		t.Fatal("bad selector")
	}
	auto := sb.Outbounds[1]
	if auto.Type != "urltest" || auto.Interval != "60s" || auto.URL != policy.URL || auto.Tolerance != 80 || !auto.Interrupt || len(auto.Outbounds) != 2 {
		t.Fatal("bad urltest")
	}
	if plain != request(path, "", "").Body.String() || strings.Contains(request("/sub/bob?token=bob-secret&format=clash", "", "").Body.String(), "remote-") {
		t.Fatal("plain links changed or leaked")
	}
	setPolicy(false)
	if strings.Contains(request(path+"&format=clash", "", "").Body.String(), "type: fallback") {
		t.Fatal("failed to revert")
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
	token = save(`{"Action":"rotate","ID":1,"Generation":3}`)
	if request("/agent/sync", "{}", old).Code != 401 {
		t.Fatal("old token still works")
	}
	save("{" + spec + `,"Action":"save","Enabled":false,"ID":1,"Generation":4}`)
	del := `{"Action":"delete","ID":1,"Generation":5}`
	if strings.Contains(request("/api/nodes", del, "").Body.String(), `"success":true`) {
		t.Fatal("deleted before drain")
	}
	sync(fleet.Report{Applied: drained.Revision})
	save(del)
	if request("/agent/sync", "{}", token).Code != 401 {
		t.Fatal("deleted node can poll")
	}
}

// Two independent reporters, one shared quota. Neither node depends on
// a local inbound, and losing an acknowledgement must not double-charge.
func TestControllerMixedFleet(t *testing.T) {
	service.InitRuntime("controller", nil)
	defer service.InitRuntime("legacy", nil)
	router := loginEngine(t)
	router.POST("/agent/sync", AgentSync)
	db := database.GetDB()
	user := model.Client{Name: "test", Enable: true, Inbounds: json.RawMessage("[]"), Config: json.RawMessage("{}"), Links: json.RawMessage("[]"), Volume: 100}
	if err := db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	tokens := []string{strings.Repeat("a", 43), strings.Repeat("b", 43)}
	for i, name := range []string{"GTT", "NTT"} {
		spec, _ := json.Marshal(service.NodeSpec{Name: name, Enabled: true, SNI: "example.org", Host: name + ".example.org", RealityPort: 443, HYPort: 443, RealityClients: []uint{user.Id}})
		n := model.RemoteNode{Name: name, Seed: name, Spec: string(spec), Generation: 1, TokenHash: fleet.Hash([]byte(tokens[i]))}
		if err := db.Create(&n).Error; err != nil {
			t.Fatal(err)
		}
	}
	poll := func(i int, report fleet.Report) fleet.Response {
		t.Helper()
		raw, _ := json.Marshal(report)
		req := httptest.NewRequest("POST", "/agent/sync", strings.NewReader(string(raw)))
		req.Header.Set("Authorization", "Bearer "+tokens[i])
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		var reply fleet.Response
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.Protocol != report.Protocol {
			t.Fatalf("node %d: %d", i, w.Code)
		}
		return reply
	}
	reports := []fleet.Report{{Protocol: 1, Health: &fleet.Health{Capabilities: &fleet.Capabilities{Agent: "test"}}}, {}}
	for i := range reports {
		reply := poll(i, reports[i])
		if reply.Config == nil || len(reply.Config.VLESS) != 1 {
			t.Fatal("missing remote grant")
		}
		reports[i].Applied = reply.Revision
		reports[i].Usage = fleet.Usage{user.Id: {Up: int64(30 + 10*i)}}
		if poll(i, reports[i]).Config != nil {
			t.Fatal("unexpected redeploy")
		}
		poll(i, reports[i])
	}
	if reports[0].Applied == reports[1].Applied {
		t.Fatal("nodes share a revision")
	}
	if err := db.First(&user, user.Id).Error; err != nil || user.Up != 70 {
		t.Fatal("duplicate charge", err)
	}
	if err := service.WithRemoteLinks(&user); err != nil || strings.Count(string(user.Links), "vless://") != 2 {
		t.Fatal("expected two confirmed links", err)
	}
	reports[0].Usage[user.Id] = fleet.Bytes{Up: 60}
	for i := range reports {
		if reply := poll(i, reports[i]); reply.Config == nil || !reply.Config.Empty() {
			t.Fatal("quota was not enforced across both nodes")
		}
	}
}
