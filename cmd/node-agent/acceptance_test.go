package main

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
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

	"github.com/alireza0/s-ui/internal/fleet"
)

var raceBuild bool

// Use an isolated sing-box pair. All listeners, handshake and content endpoints
// are loopback-only and the credentials are ephemeral.
func TestBoxAcceptance(t *testing.T) {
	bin := os.Getenv("SUI_TEST_BOX")
	if bin == "" {
		t.Skip("requires sing-box with QUIC, uTLS and V2Ray API")
	}
	runBoxAcceptance(t, bin, &process{bin: bin})
}

func runBoxAcceptance(t *testing.T, bin string, proc runtime) {
	dir := t.TempDir()
	cert, key := writeTestCert(t)
	pem, _ := os.ReadFile(cert)
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(pem)
	defer proc.stop()
	a := agent{mon: &monitor{name: "t.example.com", roots: roots}, runtime: proc, dir: dir, cert: cert, key: key}
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.Copy(w, r.Body) }))
	defer target.Close()
	hs := httptest.NewUnstartedServer(http.NotFoundHandler())
	hs.EnableHTTP2 = true
	hs.StartTLS()
	defer hs.Close()
	freePort := func() int {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		return l.Addr().(*net.TCPAddr).Port
	}
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	enc := base64.RawURLEncoding.EncodeToString
	cfg := fleet.Config{RealityPort: freePort(), HYPort: freePort(), SNI: "t.example.com", ShortID: "0123456789abcdef", PrivateKey: enc(k.Bytes()), VLESS: []fleet.User{{Name: "client-1", Password: "f8a14633-32fc-403a-8e26-d7ad464b21fd"}}, HY2: []fleet.User{{Name: "client-2", Password: "fixture-only"}}}
	data, err := cfg.Render(cert, key)
	if err != nil {
		t.Fatal(err)
	}
	data, _, err = a.prepare(data)
	if err != nil {
		t.Fatal(err)
	}
	var server object
	if err = json.Unmarshal(data, &server); err != nil {
		t.Fatal(err)
	}
	ins := server["inbounds"].([]any)
	for _, in := range ins {
		in.(object)["listen"] = "127.0.0.1"
	}
	ins[0].(object)["tls"].(object)["reality"].(object)["handshake"] = object{"server": "127.0.0.1", "server_port": hs.Listener.Addr().(*net.TCPAddr).Port}
	// The upstream Vision client uses unsafe pointer arithmetic incompatible
	// with checkptr. Race builds exercise Reality without Vision. The normal
	// acceptance suite always uses deployed Vision flow.
	if raceBuild {
		delete(ins[0].(object)["users"].([]any)[0].(object), "flow")
	}
	// Import historical users with names unrelated to their database IDs.
	delete(server, "experimental")
	for i, name := range []string{"alice", "bob"} {
		ins[i].(object)["users"].([]any)[0].(object)["name"] = name
	}
	// Exercise the historical GTT shape. The client uses the last short ID.
	shortIDs := []string{}
	for i := 1; i < 24; i++ {
		shortIDs = append(shortIDs, fmt.Sprintf("%016x", i))
	}
	ins[0].(object)["tls"].(object)["reality"].(object)["short_id"] = append(shortIDs, cfg.ShortID)
	identities := map[string]uint{"alice": 1, "bob": 2, "carol": 3, "dave": 4}
	for i, raw := range ins {
		in := raw.(object)
		users := in["users"].([]any)
		for name, id := range identities {
			if users[0].(object)["name"] == name {
				continue
			}
			u := object{"name": name}
			if i == 0 {
				u["uuid"] = fmt.Sprintf("11111111-1111-4111-8111-%012d", id)
				u["flow"] = "xtls-rprx-vision"
			} else {
				u["password"] = rand.Text()
			}
			users = append(users, u)
		}
		in["users"] = users
	}
	data, _ = json.Marshal(server)
	template, grants, err := fleet.SplitLocal(data, identities)
	if err != nil {
		t.Fatal(err)
	}
	data, a.mon.identities, err = grants.RenderLocal(template, statsAddr)
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(data, &server); err != nil {
		t.Fatal(err)
	}
	ins = server["inbounds"].([]any)
	if err = a.activate(data, false); err != nil {
		path := filepath.Join(dir, "debug.json")
		os.WriteFile(path, data, 0600)
		msg, _ := exec.Command(bin, "check", "-c", path).CombinedOutput()
		t.Fatalf("activation %v %s", err, msg)
	}
	ports := []int{freePort(), freePort()}
	client := object{"inbounds": []object{
		{"type": "http", "tag": "p1", "listen": "127.0.0.1", "listen_port": ports[0]},
		{"type": "http", "tag": "p2", "listen": "127.0.0.1", "listen_port": ports[1]},
	}, "outbounds": []object{
		{"type": "vless", "tag": "v", "server": "127.0.0.1", "server_port": cfg.RealityPort, "uuid": cfg.VLESS[0].Password, "flow": "xtls-rprx-vision", "tls": object{"enabled": true, "server_name": cfg.SNI, "utls": object{"enabled": true, "fingerprint": "chrome"}, "reality": object{"enabled": true, "public_key": enc(k.PublicKey().Bytes()), "short_id": cfg.ShortID}}},
		{"type": "hysteria2", "tag": "h", "server": "127.0.0.1", "server_port": cfg.HYPort, "password": cfg.HY2[0].Password, "tls": object{"enabled": true, "server_name": cfg.SNI, "certificate": string(pem)}},
	}, "route": object{"rules": []object{{"inbound": "p1", "outbound": "v"}, {"inbound": "p2", "outbound": "h"}}}}
	if raceBuild {
		delete(client["outbounds"].([]object)[0], "flow")
	}
	b, _ := json.Marshal(client)
	path := filepath.Join(dir, "client.json")
	if err = os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 160*time.Second)
	defer cancel()
	if bin == "" {
		client["experimental"] = object{"v2ray_api": object{"stats": object{"enabled": true, "users": []string{"probe"}}}}
		b, _ = json.Marshal(client)
		if err = os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}
		peer := &embedded{}
		if err = peer.start(path); err != nil {
			t.Fatal(err)
		}
		defer peer.stop()
	} else {
		cmd := exec.CommandContext(ctx, bin, "run", "-c", path)
		cmd.Stderr = os.Stderr
		if err = cmd.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() { cancel(); cmd.Wait() }()
	}
	time.Sleep(time.Second)
	payload := bytes.Repeat([]byte("test"), 16384)
	verify := func(i int, reconnect bool) {
		u := url.URL{Scheme: "http", Host: (&net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: ports[i]}).String()}
		c := http.Client{Timeout: 8 * time.Second, Transport: &http.Transport{Proxy: http.ProxyURL(&u), DisableKeepAlives: true}}
		// A live HY2 client may reuse a stale QUIC session until its idle timeout.
		// Keep the original client running and measure reconnection separately.
		start := time.Now()
		var r *http.Response
		for {
			r, err = c.Post(target.URL, "application/octet-stream", bytes.NewReader(payload))
			if err == nil && r.StatusCode == http.StatusOK {
				break
			}
			if r != nil {
				r.Body.Close()
			}
			if !reconnect || time.Since(start) > 55*time.Second {
				t.Fatalf("protocol %d failed to reconnect: %v", i, err)
			}
			time.Sleep(time.Second)
		}
		if reconnect {
			t.Logf("HY2 recovered in %s", time.Since(start))
		}
		defer r.Body.Close()
		reply, _ := io.ReadAll(r.Body)
		if !bytes.Equal(reply, payload) {
			t.Fatalf("protocol %d: status %d bytes %d", i, r.StatusCode, len(reply))
		}
		t.Logf("protocol %d roundtrip %d bytes", i, len(reply))
	}
	verify(0, false)
	verify(1, false)
	time.Sleep(300 * time.Millisecond)
	if err = proc.sample(ctx, a.mon, dir); err != nil {
		t.Fatal(err)
	}
	for _, id := range []uint{1, 2} {
		v := a.mon.totals[id]
		t.Logf("client %d up %d down %d", id, v.Up, v.Down)
		if v.Up < int64(len(payload)) || v.Down < int64(len(payload)) {
			t.Errorf("missing usage for %d", id)
		}
	}
	ins[0].(object)["listen_port"] = target.Listener.Addr().(*net.TCPAddr).Port
	blocked, _ := json.Marshal(server)
	if err = a.activate(blocked, false); err == nil || errors.Is(err, rollbackFailed) || !proc.healthy() {
		t.Fatal("failed port conflict rollback", err)
	}
	t.Log("port conflict rollback", err)
	before := a.mon.totals[1]
	verify(0, false)
	if bin == "" {
		verify(1, false)
	}
	if err = proc.sample(ctx, a.mon, dir); err != nil || a.mon.totals[1].Up <= before.Up {
		t.Fatal("lost traffic after rollback", err)
	}
	if bin != "" && os.Getenv("SUI_TEST_RUNTIME") == "embedded" {
		// Reuse exactly the same external-mode file, client and ledger in both directions.
		for _, next := range []runtime{&embedded{}, &process{bin: bin}} {
			if err = proc.sample(ctx, a.mon, dir); err != nil {
				t.Fatal(err)
			}
			if err = proc.stop(); err != nil {
				t.Fatal(err)
			}
			proc = next
			defer proc.stop()
			totals, err := readUsage(dir)
			if err != nil {
				t.Fatal(err)
			}
			mon := &monitor{identities: a.mon.identities, totals: totals}
			a.mon = mon
			if err = proc.start(a.active()); err != nil {
				t.Fatal(err)
			}
			verify(0, false)
			verify(1, true)
			if err = proc.sample(ctx, mon, dir); err != nil {
				t.Fatal(err)
			}
			for _, id := range []uint{1, 2} {
				if mon.totals[id].Up-totals[id].Up < int64(len(payload)) || mon.totals[id].Down-totals[id].Down < int64(len(payload)) {
					t.Fatalf("lost counters for %d after switch to %T", id, proc)
				}
			}
			raw, err := os.ReadFile(a.active())
			if err != nil || !bytes.Equal(raw, data) {
				t.Fatal("active configuration was rewritten", err)
			}
			t.Logf("preserved config and counters on %T", proc)
		}
	}
}
