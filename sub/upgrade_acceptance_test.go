package sub

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alireza0/s-ui/core"
	"github.com/alireza0/s-ui/database"
	"github.com/alireza0/s-ui/database/model"
	"github.com/alireza0/s-ui/service"
	"github.com/gin-gonic/gin"
	"github.com/sagernet/sing-box/option"
	"gopkg.in/yaml.v3"
)

// Supply a gzipped SQLite snapshot to the compiled test binary's stdin.
// Never open or upgrade the operator's database in place.
func TestUpgradeSnapshot(t *testing.T) {
	if os.Getenv("SUI_ACCEPT_SNAPSHOT") != "1" {
		t.Skip("requires explicit snapshot input")
	}
	dir := t.TempDir()
	path := filepath.ToSlash(filepath.Join(dir, "snapshot.db"))
	gz, err := gzip.NewReader(os.Stdin)
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.Copy(file, gz)
	closeErr := file.Close()
	if err != nil || closeErr != nil {
		t.Fatal("snapshot transfer failed")
	}
	tables := []string{"outbounds", "settings", "tls", "inbounds", "services", "endpoints", "users", "tokens", "stats", "clients", "changes"}
	digest := func(db *sql.DB, table string) (string, int) {
		rows, err := db.Query("SELECT * FROM " + table + " ORDER BY rowid")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		columns, err := rows.Columns()
		if err != nil {
			t.Fatal(err)
		}
		values := make([]any, len(columns))
		ptrs := make([]any, len(columns))
		for i := range values {
			ptrs[i] = &values[i]
		}
		h := sha256.New()
		count := 0
		for rows.Next() {
			if err = rows.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			fmt.Fprintf(h, "%#v\n", values)
			count++
		}
		if err = rows.Err(); err != nil {
			t.Fatal(err)
		}
		return string(h.Sum(nil)), count
	}
	before := map[string]string{}
	for pass := 0; pass < 3; pass++ {
		open := database.InitDB
		if pass == 0 {
			open = database.OpenDB
		}
		if err = open(path); err != nil {
			t.Fatal(err)
		}
		pool, err := database.GetDB().DB()
		if err != nil {
			t.Fatal(err)
		}
		func() {
			defer pool.Close()
			if pass == 2 {
				defer checkSnapshotSubscriptions(t)
			}
			var integrity string
			if pool.QueryRow("PRAGMA integrity_check").Scan(&integrity) != nil || integrity != "ok" {
				t.Fatal("integrity check failed")
			}
			for _, table := range tables {
				sum, count := digest(pool, table)
				if pass == 0 {
					before[table] = sum
					t.Logf("%s rows %d", table, count)
				} else if before[table] != sum {
					t.Errorf("data changed in %s, pass %d", table, pass)
				}
			}
			if pass > 0 {
				var n int
				if err := pool.QueryRow("SELECT COUNT(*) FROM remote_nodes WHERE usage IS NULL OR health IS NULL").Scan(&n); err != nil || n != 0 {
					t.Fatal("remote schema not ready")
				}
			}
		}()
	}
}
func checkSnapshotSubscriptions(t *testing.T) {
	db := database.GetDB()
	var clients []model.Client
	if db.Find(&clients).Error != nil {
		t.Fatal("client lookup failed")
	}
	engine := gin.New()
	NewSubHandler(engine.Group("/sub"))
	get := func(c model.Client, token, format string) (int, []byte) {
		path := "/sub/" + url.PathEscape(c.Name) + "?token=" + url.QueryEscape(token)
		if format != "" {
			path += "&format=" + format
		}
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w.Code, w.Body.Bytes()
	}
	var active []model.Client
	for _, c := range clients {
		var links []struct{ Type string }
		if json.Unmarshal(c.Links, &links) != nil {
			t.Fatal("invalid links")
		}
		for _, l := range links {
			if l.Type != "local" {
				t.Fatal("skip external links in isolated acceptance")
			}
		}
		if code, _ := get(c, "invalid-token", "json"); code != 404 {
			t.Fatal("invalid token accepted")
		}
		if !c.Enable {
			continue
		}
		for _, f := range []string{"", "clash", "json"} {
			if code, b := get(c, c.SubToken, f); code != 200 || len(b) == 0 {
				t.Fatalf("old subscription format %q status %d", f, code)
			}
		}
		if (c.Volume <= 0 || c.Down+c.Up < c.Volume) && (c.Expiry <= 0 || c.Expiry > time.Now().Unix()) {
			active = append(active, c)
		}
	}
	if len(active) == 0 {
		t.Fatal("no eligible clients")
	}
	t.Logf("eligible clients %d, legacy subscription formats verified", len(active))
	ids := []uint{active[0].Id}
	spec, _ := json.Marshal(service.NodeSpec{Name: "test", Host: "ntt.example.org", SNI: "www.example.org", RealityPort: 47867, HYPort: 443, Enabled: true, RealityClients: ids, HYClients: ids})
	n := model.RemoteNode{ID: 101, Name: "test", Seed: "local-test-seed", Spec: string(spec)}
	cfg, pub, err := service.Desired(n, active, time.Now().Unix())
	if err != nil {
		t.Fatal("desired failed")
	}
	b, _ := json.Marshal(pub)
	n.Applied = cfg.Revision()
	n.Published = string(b)
	if db.Create(&n).Error != nil {
		t.Fatal("fixture failed")
	}
	var settings service.SettingService
	p := settings.SubscriptionPolicy()
	p.Enabled = true
	if settings.SaveSubscriptionPolicy(p) != nil {
		t.Fatal("policy failed")
	}
	foreign := func(b []byte, owner uint) int {
		hits := 0
		for _, other := range clients {
			if other.Id == owner {
				continue
			}
			var links []struct{ URI string }
			if err := json.Unmarshal(other.Links, &links); err != nil {
				t.Fatal("links")
			}
			for _, l := range links {
				u, err := url.Parse(l.URI)
				if err != nil || u.User == nil {
					continue
				}
				key := u.User.Username()
				if len(key) >= 8 && strings.Contains(string(b), key) {
					hits++
				}
			}
		}
		return hits
	}
	for i, c := range active {
		for _, f := range []string{"clash", "json"} {
			code, b := get(c, c.SubToken, f)
			if code != 200 || strings.Contains(string(b), "test-vless-reality") != (i == 0) {
				t.Fatal("wrong assignment")
			}
			if hits := foreign(b, c.Id); hits > 0 {
				t.Errorf("slot %d %s contains %d foreign credentials", i+1, f, hits)
			}
			if f == "json" {
				ctx := core.Context(context.Background(), core.InboundRegistry(), core.OutboundRegistry(), core.EndpointRegistry(), core.DNSTransportRegistry(), core.ServiceRegistry(), core.CertificateProviderRegistry())
				var opt option.Options
				if err := opt.UnmarshalJSONContext(ctx, b); err != nil {
					t.Errorf("existing sing-box template parse error %T", err)
				}
			} else {
				var doc map[string]any
				if yaml.Unmarshal(b, &doc) != nil {
					t.Fatal("invalid YAML")
				}
				seen := map[string]bool{}
				for _, key := range []string{"proxies", "proxy-groups"} {
					for _, item := range proxyGroupList(doc[key]) {
						name, _ := item["name"].(string)
						if seen[name] {
							t.Error("duplicate name")
						}
						seen[name] = true
					}
				}
				if !seen["Failover"] {
					t.Fatal("missing fallback")
				}
				if i == 0 {
					t.Logf("clash proxies %d groups %d", len(proxyGroupList(doc["proxies"])), len(proxyGroupList(doc["proxy-groups"])))
				}
			}
		}
	}
}
