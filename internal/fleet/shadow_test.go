package fleet

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestShadowComparison(t *testing.T) {
	cfg := Config{SNI: "example.org", RealityPort: 443, HYPort: 443, PrivateKey: "private", ShortID: "01", VLESS: []User{{Name: "client-1", Password: "uuid"}}, HY2: []User{{Name: "client-1", Password: "secret"}}}
	data, err := cfg.Render("cert", "key")
	if err != nil {
		t.Fatal(err)
	}
	if got := CompareEmbedded(data); len(got) != 0 {
		t.Fatal(got)
	}
	for _, tc := range []struct{ from, to, want string }{
		{"0.0.0.0", "127.0.0.1", "inbounds"}, {"client-1", "alice", "stats-user-mapping"}, {"direct", "other", "outbounds"}, {"sniff", "other", "route"}, {"hysteria2", "other", "unsupported-inbound"},
	} {
		got := CompareEmbedded([]byte(strings.ReplaceAll(string(data), tc.from, tc.to)))
		if !slices.Contains(got, tc.want) {
			t.Fatal(got)
		}
	}
	if got := CompareEmbedded([]byte(`{"sensitive":"private"}`)); strings.Contains(strings.Join(got, ","), "sensitive") || !slices.Contains(got, "extra-settings") {
		t.Fatal(got)
	}
	if got := CompareEmbedded([]byte("bad")); !slices.Contains(got, "invalid-config") {
		t.Fatal(got)
	}
}

func TestLegacyWireShape(t *testing.T) {
	for _, msg := range []any{Response{}, Report{}, Health{}} {
		b, err := json.Marshal(msg)
		if err != nil || strings.Contains(string(b), "Protocol") || strings.Contains(string(b), "Capabilities") {
			t.Fatal(string(b), err)
		}
	}
}
