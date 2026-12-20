package service

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/alireza0/s-ui/database"
	"github.com/alireza0/s-ui/database/model"
)

func openTestServiceDB(t *testing.T) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	if err := database.InitDB(dbPath); err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() {
		if sqlDB, err := database.GetDB().DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
}

func TestMigrateRemoteNodesIdempotent(t *testing.T) {
	openTestServiceDB(t)
	db := database.GetDB()

	c1 := model.Client{
		Name:     "alice",
		Enable:   true,
		Config:   json.RawMessage(`{"vless":{"uuid":"00000000-0000-4000-8000-000000000001","flow":"xtls-rprx-vision"},"hysteria2":{"password":"pw1"}}`),
		Inbounds: json.RawMessage(`[]`),
	}
	if err := db.Create(&c1).Error; err != nil {
		t.Fatalf("create client: %v", err)
	}
	spec, _ := json.Marshal(NodeSpec{
		Name:           "tokyo",
		Host:           "tokyo.example.org",
		SNI:            "www.microsoft.com",
		RealityPort:    443,
		HYPort:         8443,
		Enabled:        true,
		RealityClients: []uint{c1.Id},
		HYClients:      []uint{c1.Id},
	})
	node := model.RemoteNode{
		Name:      "tokyo",
		Spec:      string(spec),
		Seed:      "0123456789abcdef0123456789abcdef",
		TokenHash: "hash-tokyo",
	}
	if err := db.Create(&node).Error; err != nil {
		t.Fatalf("create node: %v", err)
	}

	// Run twice to verify idempotency.
	if err := MigrateRemoteNodes(db); err != nil {
		t.Fatalf("MigrateRemoteNodes #1: %v", err)
	}
	if err := MigrateRemoteNodes(db); err != nil {
		t.Fatalf("MigrateRemoteNodes #2: %v", err)
	}

	var gotNode model.RemoteNode
	if err := db.First(&gotNode, node.ID).Error; err != nil {
		t.Fatalf("reload node: %v", err)
	}
	if gotNode.Host != "tokyo.example.org" || !gotNode.Enabled {
		t.Fatalf("unexpected migrated node: host=%q enabled=%v", gotNode.Host, gotNode.Enabled)
	}
	if gotNode.Spec == "" {
		t.Fatal("legacy Spec must remain intact for v1 compatibility")
	}

	var inbounds []model.Inbound
	if err := db.Preload("Tls").Where("node_id = ?", node.ID).Order("id").Find(&inbounds).Error; err != nil {
		t.Fatalf("load inbounds: %v", err)
	}
	if len(inbounds) != 2 {
		t.Fatalf("want 2 migrated inbounds, got %d", len(inbounds))
	}
	var gotClient model.Client
	if err := db.First(&gotClient, c1.Id).Error; err != nil {
		t.Fatalf("reload client: %v", err)
	}
	var assigned []uint
	if err := json.Unmarshal(gotClient.Inbounds, &assigned); err != nil {
		t.Fatalf("unmarshal client.Inbounds: %v", err)
	}
	if len(assigned) != 2 {
		t.Fatalf("want 2 assigned inbound IDs (no duplicates), got %v", assigned)
	}
	for _, in := range inbounds {
		if !slices.Contains(assigned, in.Id) {
			t.Fatalf("client.Inbounds %v missing inbound id %d", assigned, in.Id)
		}
		if in.Tls == nil || in.Tls.CertSource != "local" {
			t.Fatalf("expected local cert_source on migrated TLS for %s", in.Tag)
		}
	}
}

func TestDesiredV2ManagedCertAndEligibility(t *testing.T) {
	openTestServiceDB(t)
	db := database.GetDB()
	now := time.Now().Unix()

	node := model.RemoteNode{
		Name:      "sg",
		Host:      "sg.example.org",
		Enabled:   true,
		TokenHash: "hash-sg",
	}
	if err := db.Create(&node).Error; err != nil {
		t.Fatalf("create node: %v", err)
	}

	// Inline cert/key saved as string[] line arrays (matching Tls.vue).
	tlsRow := model.Tls{
		Name:       "sg-hy2-tls",
		CertSource: "managed",
		Server: json.RawMessage(`{
			"enabled": true,
			"server_name": "sg.example.org",
			"certificate": ["-----BEGIN CERTIFICATE-----", "CERTDATA", "-----END CERTIFICATE-----"],
			"key": ["-----BEGIN PRIVATE KEY-----", "KEYDATA", "-----END PRIVATE KEY-----"],
			"certificate_path": "/etc/ignored.pem",
			"key_path": "/etc/ignored.key"
		}`),
		Client: json.RawMessage(`{}`),
	}
	if err := db.Create(&tlsRow).Error; err != nil {
		t.Fatalf("create tls: %v", err)
	}

	in := model.Inbound{
		NodeId:  node.ID,
		Type:    "hysteria2",
		Tag:     "sg-hy2",
		Enable:  true,
		TlsId:   tlsRow.Id,
		Options: json.RawMessage(`{"listen":"0.0.0.0","listen_port":8443}`),
	}
	if err := db.Create(&in).Error; err != nil {
		t.Fatalf("create inbound: %v", err)
	}

	assigned, _ := json.Marshal([]uint{in.Id})
	eligibleClient := model.Client{
		Name:     "bob",
		Enable:   true,
		Config:   json.RawMessage(`{"hysteria2":{"password":"pw-bob"}}`),
		Inbounds: assigned,
	}
	expiredClient := model.Client{
		Name:     "expired",
		Enable:   true,
		Expiry:   now - 60,
		Config:   json.RawMessage(`{"hysteria2":{"password":"pw-old"}}`),
		Inbounds: assigned,
	}
	if err := db.Create(&eligibleClient).Error; err != nil {
		t.Fatalf("create eligible client: %v", err)
	}
	if err := db.Create(&expiredClient).Error; err != nil {
		t.Fatalf("create expired client: %v", err)
	}
	clients := []model.Client{eligibleClient, expiredClient}

	// Without managed cert capability: Cert must be nil and tls paths/inline stripped from Options.
	bNoCert, err := DesiredV2(db, node, clients, now, false)
	if err != nil {
		t.Fatalf("DesiredV2(false): %v", err)
	}
	if len(bNoCert.Inbounds) != 1 || bNoCert.Inbounds[0].Cert != nil {
		t.Fatalf("expected 1 inbound with nil Cert, got %+v", bNoCert.Inbounds)
	}
	if len(bNoCert.Inbounds[0].Users) != 1 || bNoCert.Inbounds[0].Users[0].ID != eligibleClient.Id {
		t.Fatalf("expected only eligible client, got %+v", bNoCert.Inbounds[0].Users)
	}
	var opts map[string]any
	if err := json.Unmarshal(bNoCert.Inbounds[0].Options, &opts); err != nil {
		t.Fatalf("unmarshal options: %v", err)
	}
	tlsOpts, _ := opts["tls"].(map[string]any)
	for _, forbidden := range []string{"certificate_path", "key_path", "certificate", "key"} {
		if _, exists := tlsOpts[forbidden]; exists {
			t.Fatalf("forbidden field %q leaked in options.tls", forbidden)
		}
	}

	// With managed cert capability: Cert must contain joined PEM lines.
	bWithCert, err := DesiredV2(db, node, clients, now, true)
	if err != nil {
		t.Fatalf("DesiredV2(true): %v", err)
	}
	cert := bWithCert.Inbounds[0].Cert
	if cert == nil {
		t.Fatal("expected managed certificate to be attached")
	}
	wantCert := "-----BEGIN CERTIFICATE-----\nCERTDATA\n-----END CERTIFICATE-----"
	wantKey := "-----BEGIN PRIVATE KEY-----\nKEYDATA\n-----END PRIVATE KEY-----"
	if cert.Certificate != wantCert || cert.Key != wantKey {
		t.Fatalf("unexpected managed cert:\ngot cert=%q\ngot key=%q", cert.Certificate, cert.Key)
	}
}
