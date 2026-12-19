package fleet

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestConfigOptionalFieldsBackwardCompatible(t *testing.T) {
	cfg := Config{
		RealityPort: 443,
		HYPort:      8443,
		SNI:         "example.org",
		PrivateKey:  "private",
		ShortID:     "01",
		VLESS:       []User{{Name: "client-1", Password: "uuid"}},
		HY2:         []User{{Name: "client-1", Password: "secret"}},
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"Listen", "RealityHandshakePort", "HYMasquerade", "HYObfsPassword", "HYUpMbps", "HYDownMbps"} {
		if strings.Contains(string(raw), key) {
			t.Fatalf("empty optional field %s leaked into legacy wire JSON: %s", key, raw)
		}
	}
	rendered, err := cfg.Render("cert.pem", "key.pem")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rendered), `"listen": "0.0.0.0"`) ||
		!strings.Contains(string(rendered), `"server_port": 443`) ||
		strings.Contains(string(rendered), `"masquerade"`) ||
		strings.Contains(string(rendered), `"obfs"`) ||
		strings.Contains(string(rendered), `"up_mbps"`) ||
		strings.Contains(string(rendered), `"down_mbps"`) {
		t.Fatalf("unexpected default render:\n%s", rendered)
	}
}

func TestConfigExtendedFieldsRenderAndValidate(t *testing.T) {
	cfg := Config{
		RealityPort:          443,
		HYPort:               8443,
		SNI:                  "example.org",
		PrivateKey:           "private",
		ShortID:              "01",
		VLESS:                []User{{Name: "client-1", Password: "uuid"}},
		HY2:                  []User{{Name: "client-1", Password: "secret"}},
		Listen:               "::",
		RealityHandshakePort: 8443,
		HYMasquerade:         "https://example.org",
		HYObfsPassword:       "salamander-pass",
		HYUpMbps:             100,
		HYDownMbps:           200,
	}
	rendered, err := cfg.Render("cert.pem", "key.pem")
	if err != nil {
		t.Fatal(err)
	}
	var root struct {
		Inbounds []map[string]any `json:"inbounds"`
	}
	if err := json.Unmarshal(rendered, &root); err != nil {
		t.Fatal(err)
	}
	if len(root.Inbounds) != 2 {
		t.Fatalf("expected 2 inbounds, got %d", len(root.Inbounds))
	}
	vless, hy := root.Inbounds[0], root.Inbounds[1]
	if vless["listen"] != "::" || hy["listen"] != "::" {
		t.Fatalf("expected :: listen, got %v / %v", vless["listen"], hy["listen"])
	}
	hs := vless["tls"].(map[string]any)["reality"].(map[string]any)["handshake"].(map[string]any)
	if hs["server_port"] != float64(8443) {
		t.Fatalf("expected handshake port 8443, got %v", hs["server_port"])
	}
	if hy["masquerade"] != "https://example.org" {
		t.Fatalf("unexpected masquerade: %v", hy["masquerade"])
	}
	obfs := hy["obfs"].(map[string]any)
	if obfs["type"] != "salamander" || obfs["password"] != "salamander-pass" {
		t.Fatalf("unexpected obfs: %+v", obfs)
	}
	if hy["up_mbps"] != float64(100) || hy["down_mbps"] != float64(200) {
		t.Fatalf("unexpected bandwidth limits: up=%v down=%v", hy["up_mbps"], hy["down_mbps"])
	}

	for _, bad := range []Config{
		func() Config { c := cfg; c.Listen = "not-an-ip"; return c }(),
		func() Config { c := cfg; c.RealityHandshakePort = 70000; return c }(),
		func() Config { c := cfg; c.HYMasquerade = "file:///etc/passwd"; return c }(),
		func() Config { c := cfg; c.HYUpMbps = -1; return c }(),
		func() Config { c := cfg; c.HYDownMbps = -1; return c }(),
	} {
		if _, err := bad.Render("cert.pem", "key.pem"); err == nil {
			t.Fatalf("expected validation error for %+v", bad)
		}
	}
}
