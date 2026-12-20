package fleet

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestBundleV2RenderAndValidation(t *testing.T) {
	b := BundleV2{
		Inbounds: []InboundSpec{
			{
				Tag:     "node-reality",
				Type:    "vless",
				Port:    443,
				Options: json.RawMessage(`{"tls":{"enabled":true,"server_name":"www.microsoft.com","reality":{"enabled":true,"private_key":"priv","short_id":["abcd"],"handshake":{"server":"www.microsoft.com","server_port":443}}}}`),
				Users:   []Grant{{ID: 1, Name: "client-1", UUID: "00000000-0000-4000-8000-000000000001", Flow: "xtls-rprx-vision"}},
			},
			{
				Tag:     "node-hy2",
				Type:    "hysteria2",
				Port:    8443,
				Options: json.RawMessage(`{"tls":{"enabled":true,"server_name":"node.example.org"}}`),
				Cert:    &ManagedCert{Certificate: "CERT-PEM", Key: "KEY-PEM"},
				Users:   []Grant{{ID: 1, Name: "client-1", Password: "pw1"}},
			},
		},
	}
	if b.Empty() {
		t.Fatal("expected non-empty bundle")
	}
	rev1 := b.Revision()
	if rev1 == "" || rev1 != b.Revision() {
		t.Fatal("revision must be stable and non-empty")
	}
	raw, ids, err := b.Render("", "", "")
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if ids["client-1"] != 1 {
		t.Fatalf("unexpected ids: %v", ids)
	}
	out := string(raw)
	if !strings.Contains(out, `"certificate": "CERT-PEM"`) || !strings.Contains(out, `"key": "KEY-PEM"`) {
		t.Fatalf("managed cert not injected into rendered config: %s", out)
	}

	// Reject forbidden certificate_path injection.
	bad := BundleV2{
		Inbounds: []InboundSpec{
			{
				Tag:     "bad",
				Type:    "hysteria2",
				Port:    443,
				Options: json.RawMessage(`{"tls":{"enabled":true,"certificate_path":"/etc/shadow"}}`),
				Users:   []Grant{{ID: 1, Name: "client-1", Password: "pw"}},
			},
		},
	}
	if _, _, err := bad.Render("", "", ""); err == nil {
		t.Fatal("expected error for forbidden certificate_path")
	}

	// Reject unsupported inbound type.
	badType := BundleV2{
		Inbounds: []InboundSpec{
			{
				Tag:   "x",
				Type:  "direct",
				Port:  1080,
				Users: []Grant{{ID: 1, Name: "client-1", Password: "pw"}},
			},
		},
	}
	if _, _, err := badType.Render("", "", ""); err == nil {
		t.Fatal("expected error for unsupported inbound type")
	}
}
