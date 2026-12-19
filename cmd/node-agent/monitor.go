package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/alireza0/s-ui/internal/fleet"
	api "github.com/sagernet/sing-box/experimental/v2rayapi"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

const statsAddr = "127.0.0.1:19085"

type monitor struct {
	identities       map[string]uint
	roots            *x509.CertPool
	name, probe      string
	totals, previous fleet.Usage
	generation       int
	health           fleet.Health
}

func readUsage(dir string) (fleet.Usage, error) {
	b, err := os.ReadFile(filepath.Join(dir, "usage.json"))
	u := fleet.Usage{}
	if os.IsNotExist(err) {
		return u, nil
	}
	if err != nil {
		return nil, err
	}
	if json.Unmarshal(b, &u) != nil || u == nil {
		return nil, errors.New("invalid usage ledger")
	}
	return u, nil
}

func (m *monitor) collect(ctx context.Context, dir string, generation int, addr string) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return err
	}
	defer conn.Close()
	// sing-box overrides the service name at init, but the generated client
	// still uses its original protobuf namespace.
	var reply api.QueryStatsResponse
	err = conn.Invoke(ctx, "/"+api.StatsService_ServiceDesc.ServiceName+"/QueryStats", &api.QueryStatsRequest{}, &reply)
	if err != nil {
		return err
	}
	return m.record(dir, generation, &reply)
}

func (m *monitor) record(dir string, generation int, reply *api.QueryStatsResponse) error {
	sample := fleet.Usage{}
	for _, s := range reply.Stat {
		var id uint
		var direction string
		if m.identities != nil {
			name, dir, found := strings.Cut(strings.TrimPrefix(s.Name, "user>>>"), ">>>traffic>>>")
			if !found || !strings.HasPrefix(s.Name, "user>>>") {
				continue
			}
			id = m.identities[name]
			direction = dir
			if id == 0 || s.Value < 0 {
				return errors.New("unmapped local counter")
			}
		} else if _, err := fmt.Sscanf(s.Name, "user>>>client-%d>>>traffic>>>%s", &id, &direction); err != nil || id == 0 || s.Value < 0 {
			continue
		}
		v := sample[id]
		switch direction {
		case "uplink":
			v.Up += s.Value
		case "downlink":
			v.Down += s.Value
		default:
			continue
		}
		sample[id] = v
	}
	return m.accumulate(dir, generation, sample)
}

func (m *monitor) accumulate(dir string, generation int, sample fleet.Usage) error {
	next := fleet.Usage{}
	for k, v := range m.totals {
		next[k] = v
	}
	// Missing counters in a cumulative snapshot must not reset the baseline.
	if generation == m.generation {
		for id, old := range m.previous {
			if _, ok := sample[id]; !ok && old != (fleet.Bytes{}) {
				return errors.New("incomplete traffic snapshot")
			}
		}
	}
	changed := false
	for id, v := range sample {
		old := m.previous[id]
		if generation != m.generation {
			old = fleet.Bytes{}
		}
		if old == v {
			continue
		}
		if v.Up < old.Up || v.Down < old.Down {
			return errors.New("counter regressed")
		}
		total := next[id]
		total.Up += v.Up - old.Up
		total.Down += v.Down - old.Down
		if total.Up < 0 || total.Down < 0 {
			return errors.New("traffic ledger overflow")
		}
		next[id] = total
		changed = true
	}
	if changed {
		if err := fleet.WriteState(dir, "usage.json", next); err != nil {
			return err
		}
	}
	m.totals, m.previous, m.generation = next, sample, generation
	return nil
}

func probe(ctx context.Context, endpoint string, transport http.RoundTripper) int64 {
	if endpoint == "" {
		return 0
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", endpoint, nil)
	if err != nil || req.URL.Scheme != "https" {
		return -1
	}
	start := time.Now()
	client := http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r, err := client.Do(req)
	if err != nil {
		return -1
	}
	r.Body.Close()
	if r.StatusCode < 200 || r.StatusCode >= 300 {
		return -1
	}
	return max(1, time.Since(start).Milliseconds())
}

type object = map[string]any

// Snapshot the certificate with the configuration so rollback never reads
// a newly replaced key from disk. Only the local operator supplies paths.
func (a *agent) prepare(data []byte) ([]byte, int64, error) {
	var root object
	if err := json.Unmarshal(data, &root); err != nil {
		return nil, 0, err
	}
	names := []string{}
	seen := map[string]bool{}
	var expiry int64
	ins, _ := root["inbounds"].([]any)
	for _, raw := range ins {
		in, ok := raw.(object)
		if !ok {
			return nil, 0, errors.New("invalid inbound")
		}
		users, _ := in["users"].([]any)
		for _, user := range users {
			u, _ := user.(object)
			name, _ := u["name"].(string)
			if name != "" && !seen[name] {
				names = append(names, name)
				seen[name] = true
			}
		}
		if in["type"] != "hysteria2" {
			continue
		}
		options, ok := in["tls"].(object)
		if !ok {
			return nil, 0, errors.New("invalid tls")
		}
		cert, err := os.ReadFile(a.cert)
		if err != nil {
			return nil, 0, err
		}
		key, err := os.ReadFile(a.key)
		if err != nil {
			return nil, 0, err
		}
		pair, err := tls.X509KeyPair(cert, key)
		if err != nil {
			return nil, 0, err
		}
		leaf, err := x509.ParseCertificate(pair.Certificate[0])
		if err != nil {
			return nil, 0, err
		}
		if a.mon.name == "" {
			return nil, 0, errors.New("HY2 requires -cert-name")
		}
		chain := x509.NewCertPool()
		for _, der := range pair.Certificate[1:] {
			ca, parseErr := x509.ParseCertificate(der)
			if parseErr != nil {
				return nil, 0, parseErr
			}
			chain.AddCert(ca)
		}
		if _, err = leaf.Verify(x509.VerifyOptions{DNSName: a.mon.name, Roots: a.mon.roots, Intermediates: chain}); err != nil {
			return nil, 0, err
		}
		expiry = leaf.NotAfter.Unix()
		delete(options, "certificate_path")
		delete(options, "key_path")
		options["certificate"] = strings.TrimSpace(string(cert))
		options["key"] = strings.TrimSpace(string(key))
	}
	root["experimental"] = object{"v2ray_api": object{"listen": statsAddr, "stats": object{"enabled": true, "users": names}}}
	b, err := json.MarshalIndent(root, "", "  ")
	return b, expiry, err
}

func (a *agent) observe(ctx context.Context) {
	p := a.runtime
	m := a.mon
	m.health.Running = p.healthy()
	m.health.StatsOK = false
	if m.health.Running {
		m.health.StatsOK = p.sample(ctx, m, a.dir) == nil
		data, err := os.ReadFile(a.active())
		if err == nil {
			var expires int64
			data, expires, err = a.prepare(data)
			if err == nil {
				err = a.activate(data, false)
			}
			if err == nil {
				m.health.Expires = expires
			}
		}
		m.health.CertError = err != nil
		m.health.Running = p.healthy()
		if !m.health.Running {
			a.report = fleet.Report{Failure: "rollback"}
		}
	} else {
		m.health.Expires = 0
	}
	m.health.ProbeMS = probe(ctx, m.probe, nil)
	a.report.Health = &m.health
	a.report.Usage = m.totals
}
