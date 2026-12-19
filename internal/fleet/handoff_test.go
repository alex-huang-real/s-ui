package fleet

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestHistoricalTemplate(t *testing.T) {
	raw := []byte(`{"inbounds":[{"type":"vless","tag":"r","tls":{"reality":{"short_id":["ab","cd"],"private_key":"private"}},"users":[{"name":"alice","uuid":"historical","flow":"xtls-rprx-vision"},{"name":"expired","uuid":"expired"},{"name":"disabled","uuid":"disabled"}]},{"type":"hysteria2","tag":"h","tls":{"key_path":"/local/key"},"users":[{"name":"alice","password":"original"}]}],"route":{"rules":[{"auth_user":"alice","outbound":"direct"}]}}`)
	ids := map[string]uint{"alice": 7, "expired": 0, "disabled": 0}
	template, g, err := SplitLocal(raw, ids)
	if err != nil {
		t.Fatal(err)
	}
	wire, _ := json.Marshal(g)
	if bytes.Contains(wire, []byte("private")) || bytes.Contains(wire, []byte("/local")) || bytes.Contains(template, []byte("historical")) || len(g["r"]) != 1 {
		t.Fatal("template separation")
	}
	rendered, names, err := g.RenderLocal(template, "127.0.0.1:19085")
	if err != nil || names["alice"] != 7 {
		t.Fatal("identity map", err)
	}
	var compact bytes.Buffer
	if err = json.Compact(&compact, rendered); err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{`"short_id":["ab","cd"]`, `"flow":"xtls-rprx-vision"`, `"auth_user":"alice"`, `"password":"original"`, `"key_path":"/local/key"`, `"uuid":"historical"`} {
		if !bytes.Contains(compact.Bytes(), []byte(part)) {
			t.Fatal("missing", part)
		}
	}
	for _, bad := range []string{"unknown", "trojan"} {
		if _, _, err := SplitLocal(bytes.Replace(raw, []byte("vless"), []byte(bad), 1), ids); err == nil {
			t.Fatal("unsupported inbound")
		}
	}
}
