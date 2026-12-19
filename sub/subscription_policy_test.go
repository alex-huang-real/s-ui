package sub

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/alireza0/s-ui/service"
	"gopkg.in/yaml.v3"
)

func TestManagedGroups(t *testing.T) {
	antiProbingDB(t)
	const template = `mode: rule
proxies:
  - {name: static, type: http, server: 127.0.0.1, port: 10100}
proxy-groups:
  - {name: Proxy, type: select, proxies: [static, DIRECT]}
  - {name: Auto, type: url-test, proxies: [static]}
  - {name: Failover, type: fallback, proxies: [static]}
  - {name: Media, type: select, proxies: [Proxy, static]}
rules:
  - DOMAIN,example.org,Media
  - MATCH,Proxy
`
	svc := &ClashService{}
	p := service.SubscriptionPolicy{Enabled: true, Interval: 45, Tolerance: 75, URL: "https://127.0.0.1:19001/check"}
	obs := []map[string]any{}
	for i, name := range []string{"local", "remote-1-ntt-reality", "local", "Auto"} {
		obs = append(obs, map[string]any{"type": "http", "tag": name, "server": "127.0.0.1", "server_port": float64(11000 + i)})
	}
	for _, first := range []bool{false, true} {
		p.RemoteFirst = first
		if err := svc.SettingService.SaveSubscriptionPolicy(p); err != nil {
			t.Fatal(err)
		}
		result, err := svc.ConvertToClashMeta(&obs, template)
		if err != nil {
			t.Fatal(err)
		}
		var cfg struct {
			Groups []struct {
				Name    string
				Proxies []string
			} `yaml:"proxy-groups"`
			Rules []string
		}
		if err = yaml.Unmarshal([]byte(result), &cfg); err != nil {
			t.Fatal(err)
		}
		want := []string{"local", "local-2", "Auto-2", "remote-1-ntt-reality"}
		if first {
			want = []string{"remote-1-ntt-reality", "local", "local-2", "Auto-2"}
		}
		g := cfg.Groups
		if len(g) != 4 || !slices.Equal(g[1].Proxies, want) || !slices.Equal(g[2].Proxies, want) || !slices.Contains(g[0].Proxies, "static") || g[3].Name != "Media" || !slices.Equal(cfg.Rules, []string{"DOMAIN,example.org,Media", "MATCH,Proxy"}) {
			t.Fatalf("unexpected result %s", result)
		}
		if binary := os.Getenv("SUI_TEST_MIHOMO"); binary != "" {
			dir := t.TempDir()
			path := filepath.Join(dir, "config.yaml")
			if err = os.WriteFile(path, []byte(result), 0600); err != nil {
				t.Fatal(err)
			}
			if output, err := exec.Command(binary, "-d", dir, "-f", path, "-t").CombinedOutput(); err != nil {
				t.Fatalf("%v %s", err, output)
			}
			t.Log("Mihomo accepted the generated profile")
		}
	}
}

func TestPolicyValidation(t *testing.T) {
	antiProbingDB(t)
	var svc service.SettingService
	p := svc.SubscriptionPolicy()
	if p.Enabled {
		t.Fatal("must opt in")
	}
	p.Enabled = true
	if err := svc.SaveSubscriptionPolicy(p); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"http://localhost", "https://example.org/#test", "https://name:secret@host", "https://", "file:///tmp/test"} {
		candidate := p
		candidate.URL = bad
		if svc.SaveSubscriptionPolicy(candidate) == nil {
			t.Fatal("accepted invalid probe")
		}
	}
	for _, v := range []int{-1, 0, 29, 1801} {
		candidate := p
		candidate.Interval = v
		if svc.SaveSubscriptionPolicy(candidate) == nil {
			t.Fatal("accepted invalid interval")
		}
	}
	if svc.SubscriptionPolicy() != p {
		t.Fatal("invalid save replaced policy")
	}
}
