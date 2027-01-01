package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alireza0/s-ui/database"
	"github.com/alireza0/s-ui/database/model"
	"github.com/alireza0/s-ui/internal/fleet"
	"github.com/alireza0/s-ui/service"
)

func TestRemoteV2PureNameNodeAndSync(t *testing.T) {
	service.InitRuntime("controller", nil)
	defer service.InitRuntime("legacy", nil)

	e := loginEngine(t)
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

	login := request("/api/login", "user=admin&pass=admin", "")
	if login.Code != http.StatusOK || len(login.Result().Cookies()) == 0 {
		t.Fatalf("login failed: %d %s", login.Code, login.Body.String())
	}
	cookie = login.Result().Cookies()[0]

	// Create pure-name node (no RealityPort/HYPort).
	createResp := request("/api/nodes", `{"Action":"save","Name":"edge-v2","Host":"edge.example.org","Enabled":true}`, "")
	if createResp.Code != http.StatusOK {
		t.Fatalf("create node HTTP %d: %s", createResp.Code, createResp.Body.String())
	}
	var createBody struct {
		Success bool
		Msg     string
		Obj     struct {
			Token string `json:"token"`
		}
	}
	if err := json.Unmarshal(createResp.Body.Bytes(), &createBody); err != nil || !createBody.Success || len(createBody.Obj.Token) != 43 {
		t.Fatalf("unexpected create response: %s", createResp.Body.String())
	}
	token := createBody.Obj.Token

	db := database.GetDB()
	var node model.RemoteNode
	if err := db.Where("name = ?", "edge-v2").First(&node).Error; err != nil {
		t.Fatalf("load created node: %v", err)
	}
	if node.Host != "edge.example.org" || !node.Enabled || node.Spec != "" {
		t.Fatalf("unexpected pure-name node row: %+v", node)
	}

	// Attach a managed-cert HY2 inbound and an eligible client.
	tlsRow := model.Tls{
		Name:       "edge-tls",
		CertSource: "managed",
		Server:     json.RawMessage(`{"enabled":true,"server_name":"edge.example.org","certificate":["CERT-A","CERT-B"],"key":["KEY-A","KEY-B"]}`),
		Client:     json.RawMessage(`{}`),
	}
	if err := db.Create(&tlsRow).Error; err != nil {
		t.Fatalf("create tls: %v", err)
	}
	inb := model.Inbound{
		NodeId:  node.ID,
		Type:    "hysteria2",
		Tag:     "edge-hy2",
		Enable:  true,
		TlsId:   tlsRow.Id,
		Options: json.RawMessage(`{"listen":"0.0.0.0","listen_port":8443}`),
	}
	if err := db.Create(&inb).Error; err != nil {
		t.Fatalf("create inbound: %v", err)
	}
	inbIDs, _ := json.Marshal([]uint{inb.Id})
	client := model.Client{
		Name:     "u1",
		Enable:   true,
		Config:   json.RawMessage(`{"hysteria2":{"password":"pw-u1"}}`),
		Inbounds: inbIDs,
	}
	if err := db.Create(&client).Error; err != nil {
		t.Fatalf("create client: %v", err)
	}

	// Sync without ManagedCertificates capability -> Cert must be omitted.
	syncNoCap, _ := json.Marshal(fleet.Report{
		Protocol: fleet.ProtocolVersionV2,
		Health:   &fleet.Health{Capabilities: &fleet.Capabilities{ManagedCertificates: false}},
	})
	w1 := request("/agent/sync", string(syncNoCap), token)
	if w1.Code != http.StatusOK {
		t.Fatalf("sync #1 HTTP %d", w1.Code)
	}
	var r1 fleet.Response
	if err := json.Unmarshal(w1.Body.Bytes(), &r1); err != nil {
		t.Fatalf("decode r1: %v", err)
	}
	if r1.Protocol != fleet.ProtocolVersionV2 || r1.Bundle == nil || len(r1.Bundle.Inbounds) != 1 || r1.Bundle.Inbounds[0].Cert != nil {
		t.Fatalf("unexpected r1: %+v", r1)
	}

	// Sync with ManagedCertificates capability -> Cert must be included with joined PEM.
	syncWithCap, _ := json.Marshal(fleet.Report{
		Protocol: fleet.ProtocolVersionV2,
		Health:   &fleet.Health{Capabilities: &fleet.Capabilities{ManagedCertificates: true}},
	})
	w2 := request("/agent/sync", string(syncWithCap), token)
	if w2.Code != http.StatusOK {
		t.Fatalf("sync #2 HTTP %d", w2.Code)
	}
	var r2 fleet.Response
	if err := json.Unmarshal(w2.Body.Bytes(), &r2); err != nil {
		t.Fatalf("decode r2: %v", err)
	}
	if r2.Bundle == nil || r2.Bundle.Inbounds[0].Cert == nil || r2.Bundle.Inbounds[0].Cert.Certificate != "CERT-A\nCERT-B" {
		t.Fatalf("expected managed cert in r2, got %+v", r2.Bundle)
	}

	// Acknowledge revision -> next sync omits Bundle and persists Applied.
	ack, _ := json.Marshal(fleet.Report{
		Protocol: fleet.ProtocolVersionV2,
		Applied:  r2.Revision,
		Health:   &fleet.Health{Capabilities: &fleet.Capabilities{ManagedCertificates: true}},
	})
	w3 := request("/agent/sync", string(ack), token)
	if w3.Code != http.StatusOK {
		t.Fatalf("sync #3 HTTP %d", w3.Code)
	}
	var r3 fleet.Response
	if err := json.Unmarshal(w3.Body.Bytes(), &r3); err != nil {
		t.Fatalf("decode r3: %v", err)
	}
	if r3.Bundle != nil || r3.Revision != r2.Revision {
		t.Fatalf("expected empty ack bundle, got %+v", r3)
	}
	if err := db.First(&node, node.ID).Error; err != nil {
		t.Fatalf("reload node: %v", err)
	}
	if node.Applied != r2.Revision {
		t.Fatalf("node.Applied = %q, want %q", node.Applied, r2.Revision)
	}

	// Simulate a migrated v1->v2 node: Spec is still populated while projected
	// inbound exists and agent reports a v2 revision without ManagedCertificates.
	if err := db.Model(&node).Update("spec", `{"Name":"edge-v2","Host":"edge.example.org","SNI":"edge.example.org","RealityPort":443,"HYPort":8443,"Enabled":true}`).Error; err != nil {
		t.Fatalf("set legacy spec: %v", err)
	}
	ackNoCap, _ := json.Marshal(fleet.Report{
		Protocol: fleet.ProtocolVersionV2,
		Applied:  r1.Revision,
		Health:   &fleet.Health{Capabilities: &fleet.Capabilities{ManagedCertificates: false}},
	})
	wAckNoCap := request("/agent/sync", string(ackNoCap), token)
	if wAckNoCap.Code != http.StatusOK {
		t.Fatalf("sync ackNoCap HTTP %d", wAckNoCap.Code)
	}
	wList := request("/api/nodes", "", "")
	var listResp struct {
		Success bool
		Obj     struct {
			Nodes []struct {
				ID      uint
				Ready   bool
				Applied string
				Desired string
			}
		}
	}
	if err := json.Unmarshal(wList.Body.Bytes(), &listResp); err != nil || !listResp.Success || len(listResp.Obj.Nodes) != 1 {
		t.Fatalf("unexpected /api/nodes response: %s", wList.Body.String())
	}
	if !listResp.Obj.Nodes[0].Ready || listResp.Obj.Nodes[0].Applied != listResp.Obj.Nodes[0].Desired {
		t.Fatalf("expected migrated v2 node Ready=true, got %+v", listResp.Obj.Nodes[0])
	}
	// Restore pure v2 node state before the delete assertions below.
	if err := db.Model(&node).Update("spec", "").Error; err != nil {
		t.Fatalf("clear legacy spec: %v", err)
	}

	// Delete must fail while enabled or while an inbound is still bound.
	delFail, _ := json.Marshal(map[string]any{"Action": "delete", "ID": node.ID, "Generation": node.Generation})
	wDel1 := request("/api/nodes", string(delFail), "")
	var d1 struct{ Success bool }
	_ = json.Unmarshal(wDel1.Body.Bytes(), &d1)
	if d1.Success {
		t.Fatal("delete must fail while node is enabled with bound inbound")
	}

	// Disable node and remove inbound -> delete succeeds.
	disableBody, _ := json.Marshal(map[string]any{"Action": "save", "ID": node.ID, "Generation": node.Generation, "Name": "edge-v2", "Host": "edge.example.org", "Enabled": false})
	wDis := request("/api/nodes", string(disableBody), "")
	var dis struct{ Success bool }
	_ = json.Unmarshal(wDis.Body.Bytes(), &dis)
	if !dis.Success {
		t.Fatalf("disable failed: %s", wDis.Body.String())
	}
	if err := db.Delete(&inb).Error; err != nil {
		t.Fatalf("delete inbound: %v", err)
	}
	if err := db.First(&node, node.ID).Error; err != nil {
		t.Fatalf("reload node: %v", err)
	}
	delOk, _ := json.Marshal(map[string]any{"Action": "delete", "ID": node.ID, "Generation": node.Generation})
	wDel2 := request("/api/nodes", string(delOk), "")
	var d2 struct{ Success bool }
	_ = json.Unmarshal(wDel2.Body.Bytes(), &d2)
	if !d2.Success {
		t.Fatalf("expected delete to succeed, got %s", wDel2.Body.String())
	}
}
