//go:build cgo

package main

import (
	"bytes"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/alireza0/s-ui/app"
	"github.com/alireza0/s-ui/database"
	"github.com/alireza0/s-ui/database/model"
	"github.com/alireza0/s-ui/internal/fleet"
	"github.com/alireza0/s-ui/service"
)

// Use freshly built executables and a disposable database. Requires exclusive
// access to the agent's loopback statistics port.
func TestProcessHandoff(t *testing.T) {
	panel, agent, box := os.Getenv("SUI_TEST_PANEL"), os.Getenv("SUI_TEST_AGENT"), os.Getenv("SUI_TEST_BOX")
	if panel == "" || agent == "" || box == "" {
		t.Skip("set SUI_TEST_PANEL, SUI_TEST_AGENT, SUI_TEST_BOX")
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	root := t.TempDir()
	dir, lock := filepath.Join(root, "owner"), filepath.Join(root, "owner.lock")
	t.Setenv("SUI_DB_FOLDER", root)
	t.Setenv("SUI_RUNTIME_LOCK", lock)
	t.Setenv("SUI_HANDOFF_DIR", "")
	port := func() int {
		l, e := net.Listen("tcp4", "127.0.0.1:0")
		must(e)
		defer l.Close()
		return l.Addr().(*net.TCPAddr).Port
	}
	web, sub, in, proxy := port(), port(), port(), port()
	s := httptest.NewTLSServer(nil)
	cert := s.TLS.Certificates[0]
	s.Close()
	key, e := x509.MarshalPKCS8PrivateKey(cert.PrivateKey)
	must(e)
	crt, k := filepath.Join(root, "cert.pem"), filepath.Join(root, "key.pem")
	must(os.WriteFile(crt, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]}), 0600))
	must(os.WriteFile(k, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}), 0600))
	a := app.NewApp()
	must(a.InitMode("shadow"))
	db := database.GetDB()
	sqlDB, e := db.DB()
	must(e)
	defer sqlDB.Close()
	for name, v := range map[string]string{"webPort": fmt.Sprint(web), "subPort": fmt.Sprint(sub), "webListen": "127.0.0.1", "subListen": "127.0.0.1", "webCertFile": crt, "webKeyFile": k, "webPath": "/app/", "config": "{}"} {
		must(db.Where("key = ?", name).Delete(&model.Setting{}).Error)
		must(db.Create(&model.Setting{Key: name, Value: v}).Error)
	}
	const uuid = "f8a14633-32fc-403a-8e26-d7ad464b21fd"
	must(db.Create(&model.Inbound{Id: 1, Enable: true, Type: "vless", Tag: "legacy", Options: json.RawMessage(fmt.Sprintf(`{"listen":"127.0.0.1","listen_port":%d}`, in))}).Error)
	must(db.Create(&model.Client{Name: "alice", Enable: true, SubToken: "test", Inbounds: json.RawMessage("[1]"), Links: json.RawMessage("[]"), Config: json.RawMessage(fmt.Sprintf(`{"vless":{"name":"alice","uuid":"%s"}}`, uuid))}).Error)
	must(service.CheckHandoff(db, dir))
	must(a.Start())
	if !a.GetCore().IsRunning() {
		a.Stop()
		t.Fatal("embedded core failed")
	}
	start := func(bin string, args ...string) *exec.Cmd {
		cmd := exec.Command(bin, args...)
		cmd.Dir = root
		cmd.Stderr = os.Stderr
		must(cmd.Start())
		return cmd
	}
	kill := func(cmd *exec.Cmd) {
		if cmd != nil && cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}
	client := filepath.Join(root, "client.json")
	must(os.WriteFile(client, []byte(fmt.Sprintf(`{"log":{"disabled":true},"inbounds":[{"type":"http","listen":"127.0.0.1","listen_port":%d}],"outbounds":[{"type":"vless","server":"127.0.0.1","server_port":%d,"uuid":"%s"}]}`, proxy, in, uuid)), 0600))
	c := start(box, "run", "-c", client)
	defer kill(c)
	echo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { b, _ := io.ReadAll(r.Body); _, _ = w.Write(b) }))
	defer echo.Close()
	u, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", proxy))
	httpClient := http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{Proxy: http.ProxyURL(u), DisableKeepAlives: true}}
	wait := func(ok func() bool) {
		t.Helper()
		for until := time.Now().Add(35 * time.Second); time.Now().Before(until); time.Sleep(250 * time.Millisecond) {
			if ok() {
				return
			}
		}
		t.Fatal("timeout")
	}
	body := bytes.Repeat([]byte("x"), 65536)
	exchange := func() bool {
		r, e := httpClient.Post(echo.URL, "application/octet-stream", bytes.NewReader(body))
		if e != nil {
			return false
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		return bytes.Equal(b, body)
	}
	read := func() model.Client { var x model.Client; must(db.First(&x).Error); return x }
	wait(exchange)
	must(a.Shutdown())
	base := read()
	t.Log("embedded", base.Up, base.Down)
	if base.Up < 65536 || base.Down < 65536 {
		t.Fatal("embedded traffic missing")
	}
	must(service.BeginHandoff(db, dir, lock))
	if open, err := service.HandoffOpen(db); err != nil || !open {
		t.Fatal("handoff guard", err)
	}
	cp := start(panel, "--mode", "controller")
	defer func() { kill(cp) }()
	time.Sleep(time.Second)
	args := []string{"-handoff", "-state", dir, "-panel", fmt.Sprintf("https://127.0.0.1:%d/app/agent/sync", web), "-panel-ca", crt}
	if os.Getenv("SUI_TEST_RUNTIME") == "embedded" {
		args = append(args, "-runtime", "embedded", "-bin", filepath.Join(root, "absent"))
	} else {
		args = append(args, "-bin", box)
	}
	ag := start(agent, args...)
	seal := func() { must(os.WriteFile(filepath.Join(dir, "seal.request"), nil, 0600)) }
	defer func() {
		if ag.ProcessState == nil {
			seal()
			_ = ag.Wait()
		}
	}()
	wait(func() bool { var h service.LocalHandoff; must(db.First(&h).Error); return h.Applied != "" })
	migrate := func(step string) {
		cmd := start(panel, "--grants", step)
		must(cmd.Wait())
	}
	if os.Getenv("SUI_TEST_GRANTS") == "1" {
		for _, step := range []string{"shadow", "shadow", "check", "read", "write"} {
			migrate(step)
		}
		user := read()
		must(service.WithRemoteLinks(&user))
		if string(user.Inbounds) != "[1]" {
			t.Fatal("confirmed local route missing")
		}
		t.Log("P2 switched without changing client or restarting agent")
		svc := service.InitRuntime("controller", nil)
		applied := func() string { var h service.LocalHandoff; must(db.First(&h).Error); return h.Applied }
		original := applied()
		setRoutes := func(keys string) {
			st, err := service.AccessState(db)
			must(err)
			payload := fmt.Sprintf(`{"id":%d,"name":"alice","enable":true,"config":%s,"links":[],"grantVersion":%d,"grantKeys":%s}`, base.Id, base.Config, st.ID, keys)
			_, err = svc.Save("clients", "edit", json.RawMessage(payload), "localhost", "test", "127.0.0.1")
			must(err)
			if x := read(); x.Up != base.Up || x.Down != base.Down || x.TotalUp != base.TotalUp || x.TotalDown != base.TotalDown {
				t.Fatal("access edit changed accounting")
			}
		}
		visible := func() bool {
			c := read()
			must(service.WithRemoteLinks(&c))
			return string(c.Inbounds) == "[1]"
		}
		setRoutes("[]")
		if visible() {
			t.Fatal("revocation not immediate")
		}
		wait(func() bool { v := applied(); return v != "" && v != original })
		if exchange() {
			t.Fatal("revoked client connected")
		}
		setRoutes(`["local:1"]`)
		if visible() {
			t.Fatal("unconfirmed route published")
		}
		wait(visible)
		if applied() != original {
			t.Fatal("changed restored revision")
		}
		t.Log("P2 revoked, refused reconnect and republished after confirmation")
	}
	kill(cp)
	wait(exchange)
	wait(func() bool {
		var usage fleet.Usage
		return fleet.ReadState(dir, "usage.json", &usage) == nil && usage[base.Id].Up >= 65536 && usage[base.Id].Down >= 65536
	})
	if x := read(); x.Up != base.Up || x.Down != base.Down {
		t.Fatal("unexpected charge while offline")
	}
	t.Log("durable offline sample")
	if os.Getenv("SUI_TEST_RUNTIME") == "embedded" {
		// Kill only after the sample is durable. Recovery must not need a live panel.
		kill(ag)
		ag = start(agent, args...)
		wait(exchange)
		wait(func() bool {
			var u fleet.Usage
			return fleet.ReadState(dir, "usage.json", &u) == nil && u[base.Id].Up >= 131072 && u[base.Id].Down >= 131072
		})
		t.Log("offline restart restored grants and ledger")
	}
	cp = start(panel, "--mode", "controller")
	wait(func() bool { x := read(); return x.Up >= base.Up+65536 && x.Down >= base.Down+65536 })
	t.Log("replayed offline usage")
	if os.Getenv("SUI_TEST_GRANTS") == "1" {
		migrate("check")
		migrate("rollback")
	}
	kill(cp)
	wait(exchange)
	seal()
	must(ag.Wait())
	var ledger fleet.Ledger
	must(fleet.ReadState(dir, "sealed.json", &ledger))
	v := ledger.Totals[base.Id]
	minimum := int64(131072)
	if os.Getenv("SUI_TEST_RUNTIME") == "embedded" {
		minimum += 65536
	}
	if v.Up < minimum || v.Down < minimum {
		t.Fatal("missing tail", v)
	}
	for range 2 {
		cmd := start(panel, "--return-handoff", dir)
		must(cmd.Wait())
		x := read()
		if x.Up != base.Up+v.Up || x.Down != base.Down+v.Down {
			t.Fatal("incorrect delta", x.Up, x.Down, v)
		}
	}
	t.Log("sealed and returned twice", v)
	var b fleet.LocalBundle
	must(fleet.ReadState(dir, "bundle.json", &b))
	if _, err := service.SyncLocal(db, b.Token, fleet.Report{Epoch: b.Epoch, Usage: ledger.Totals}); err == nil {
		t.Fatal("closed epoch accepted")
	}
	legacy := start(panel, "--mode=legacy")
	defer kill(legacy)
	wait(exchange)
	t.Log("same client after rollback")
}
