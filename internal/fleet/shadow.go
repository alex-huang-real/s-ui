package fleet

import (
	"encoding/json"
	"reflect"
	"sort"
	"strconv"
	"strings"
)

// CompareEmbedded round-trips only fields understood by the v1 renderer.
// Differences are conservative: even a missing default requires review.
// The candidate never leaves memory. Only fixed category names are returned.
func CompareEmbedded(raw []byte) []string {
	var src map[string]any
	if json.Unmarshal(raw, &src) != nil || src == nil {
		return []string{"invalid-config"}
	}
	type obj = map[string]any
	asMap := func(x any) obj { m, _ := x.(obj); return m }
	str := func(x any) string { s, _ := x.(string); return s }
	list := func(x any) []any { a, _ := x.([]any); return a }
	cfg := Config{RealityPort: 1, HYPort: 1, SNI: "unused.invalid"}
	var cert, key string
	issues := map[string]bool{}
	for _, item := range list(src["inbounds"]) {
		in := asMap(item)
		tls := asMap(in["tls"])
		port, _ := in["listen_port"].(float64)
		users := list(in["users"])
		for _, v := range users {
			name := str(asMap(v)["name"])
			id, err := strconv.ParseUint(strings.TrimPrefix(name, "client-"), 10, 64)
			if err != nil || id == 0 || name != "client-"+strconv.FormatUint(id, 10) {
				issues["stats-user-mapping"] = true
			}
		}
		if len(users) == 0 {
			issues["empty-inbound"] = true
		}
		switch str(in["type"]) {
		case "vless":
			r := asMap(tls["reality"])
			cfg.SNI = str(tls["server_name"])
			cfg.RealityPort = int(port)
			cfg.PrivateKey = str(r["private_key"])
			if ids := list(r["short_id"]); len(ids) == 1 {
				cfg.ShortID = str(ids[0])
			}
			if cfg.PrivateKey == "" || cfg.ShortID == "" {
				issues["reality-credentials"] = true
			}
			for _, v := range users {
				u := asMap(v)
				cfg.VLESS = append(cfg.VLESS, User{Name: str(u["name"]), Password: str(u["uuid"])})
			}
		case "hysteria2":
			cfg.HYPort = int(port)
			cert, key = str(tls["certificate_path"]), str(tls["key_path"])
			for _, v := range users {
				u := asMap(v)
				cfg.HY2 = append(cfg.HY2, User{Name: str(u["name"]), Password: str(u["password"])})
			}
		default:
			issues["unsupported-inbound"] = true
		}
	}
	if cfg.Empty() {
		issues["no-agent-users"] = true
	}
	data, err := cfg.Render(cert, key)
	var dst obj
	if err != nil || json.Unmarshal(data, &dst) != nil {
		issues["render"] = true
	}
	for _, k := range []string{"inbounds", "outbounds", "route"} {
		if !reflect.DeepEqual(src[k], dst[k]) {
			issues[k] = true
		}
		delete(src, k)
	}
	for _, v := range src {
		if v != nil {
			issues["extra-settings"] = true
		}
	}
	result := make([]string, 0, len(issues))
	for k := range issues {
		result = append(result, k)
	}
	sort.Strings(result)
	return result
}
