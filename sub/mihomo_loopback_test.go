package sub

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alireza0/s-ui/service"
	"gopkg.in/yaml.v3"
)

// Optional integration test with an isolated Mihomo and two local HTTP proxy
// doubles. No forwarding, external DNS, TUN, controller or system proxy edits.
func TestMihomoLoopback(t *testing.T) {
	binary := os.Getenv("SUI_TEST_MIHOMO")
	if binary == "" {
		t.Skip("set SUI_TEST_MIHOMO to run the loopback fixture")
	}
	antiProbingDB(t)
	var down atomic.Bool
	var obs []map[string]any
	for _, name := range []string{"local", "remote-1-backup"} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if down.Load() && name == "local" {
				panic(http.ErrAbortHandler)
			}
			if r.Method == "CONNECT" {
				conn, rw, err := w.(http.Hijacker).Hijack()
				if err != nil {
					return
				}
				defer conn.Close()
				conn.SetDeadline(time.Now().Add(2 * time.Second))
				fmt.Fprint(conn, "HTTP/1.1 200 Connection Established\r\n\r\n")
				req, err := http.ReadRequest(rw.Reader)
				if err != nil {
					return
				}
				if req.URL.Path == "/check" {
					fmt.Fprint(conn, "HTTP/1.1 204 No Content\r\nConnection: close\r\n\r\n")
				} else {
					fmt.Fprintf(conn, "HTTP/1.1 200 OK\r\nConnection: close\r\nContent-Length: %d\r\n\r\n%s", len(name), name)
				}
				return
			}
			if r.URL.Path == "/check" {
				w.WriteHeader(204)
				return
			}
			fmt.Fprint(w, name)
		}))
		defer server.Close()
		obs = append(obs, map[string]any{"type": "http", "tag": name, "server": "127.0.0.1", "server_port": float64(server.Listener.Addr().(*net.TCPAddr).Port)})
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	svc := &ClashService{}
	p := service.SubscriptionPolicy{Enabled: true, Interval: 30, Tolerance: 50, URL: "https://127.0.0.1/check"}
	if err = svc.SettingService.SaveSubscriptionPolicy(p); err != nil {
		t.Fatal(err)
	}
	raw, err := svc.ConvertToClashMeta(&obs, "mode: rule\nrules: ['MATCH,Proxy']\n")
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err = yaml.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatal(err)
	}
	cfg["port"] = port
	cfg["allow-lan"] = false
	cfg["bind-address"] = "127.0.0.1"
	// Speed up checks and use HTTP only in this local fixture.
	for _, g := range proxyGroupList(cfg["proxy-groups"]) {
		if g["type"] != "select" {
			g["url"] = "http://127.0.0.1/check"
			g["interval"] = 1
		}
	}
	data, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err = os.WriteFile(filepath.Join(dir, "config.yaml"), data, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "-d", dir, "-f", filepath.Join(dir, "config.yaml"))
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); cmd.Wait() }()
	u, _ := url.Parse("http://" + addr)
	client := http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(u), DisableKeepAlives: true}, Timeout: time.Second}
	for _, want := range []string{"local", "remote-1-backup", "local"} {
		down.Store(want != "local")
		deadline := time.Now().Add(12 * time.Second)
		for {
			if time.Now().After(deadline) {
				t.Fatalf("no switch to %s", want)
			}
			time.Sleep(300 * time.Millisecond)
			r, err := client.Get("http://127.0.0.1/identify")
			if err != nil {
				continue
			}
			b, _ := io.ReadAll(io.LimitReader(r.Body, 128))
			r.Body.Close()
			if string(b) == want {
				t.Logf("observed %s", want)
				break
			}
		}
	}
}
