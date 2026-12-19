package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"github.com/alireza0/s-ui/internal/fleet"
	api "github.com/sagernet/sing-box/experimental/v2rayapi"
	"google.golang.org/grpc"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type testStats struct {
	api.UnimplementedStatsServiceServer
}

func (testStats) QueryStats(context.Context, *api.QueryStatsRequest) (*api.QueryStatsResponse, error) {
	return &api.QueryStatsResponse{Stat: []*api.Stat{
		{Name: "user>>>client-1>>>traffic>>>uplink", Value: 10},
		{Name: "user>>>client-1>>>traffic>>>downlink", Value: 20},
		{Name: "inbound>>>client-1>>>traffic>>>downlink", Value: 900},
	}}, nil
}
func TestStatsRestart(t *testing.T) {
	dir := t.TempDir()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	api.RegisterStatsServiceServer(server, testStats{})
	go server.Serve(listener)
	defer server.Stop()
	m := monitor{}
	for _, pid := range []int{1, 1, 2} {
		if err = m.collect(context.Background(), dir, pid, listener.Addr().String()); err != nil {
			t.Fatal(err)
		}
	}
	u, err := readUsage(dir)
	if err != nil || u[1].Up != 20 || u[1].Down != 40 {
		t.Fatal(u, err)
	}
}
func TestRenewal(t *testing.T) {
	proc := &fakeProcess{}
	cert, key := writeTestCert(t)
	a := agent{dir: t.TempDir(), runtime: proc, cert: cert, key: key, mon: &monitor{name: "t.example.com"}}
	a.mon.roots = x509.NewCertPool()
	trust := func(path string) {
		data, err := os.ReadFile(path)
		if err != nil || !a.mon.roots.AppendCertsFromPEM(data) {
			t.Fatal("invalid fixture")
		}
	}
	trust(cert)
	cfg := fleet.Config{SNI: "www.example.com", RealityPort: 443, HYPort: 443, HY2: []fleet.User{{Name: "client-1", Password: "pw"}}}
	if err := a.apply(cfg); err != nil {
		t.Fatal(err)
	}
	old, _ := os.ReadFile(a.active())
	if !bytes.Contains(old, []byte(statsAddr)) || bytes.Contains(old, []byte("key_path")) {
		t.Fatal("not snapshotted")
	}
	cert2, key2 := writeTestCert(t)
	a.cert = cert2
	if a.apply(cfg) == nil || proc.stops != 1 {
		t.Fatal("accepted mismatched key")
	}
	a.key = key2
	if a.apply(cfg) == nil {
		t.Fatal("untrusted certificate")
	}
	trust(cert2)
	a.mon.name = "wrong.example.com"
	if a.apply(cfg) == nil || proc.stops != 1 {
		t.Fatal("wrong domain")
	}
	a.mon.name = "t.example.com"
	proc.rejectCandidate = true
	if a.apply(cfg) == nil || !proc.running {
		t.Fatal("failed rollback")
	}
	unchanged, _ := os.ReadFile(a.active())
	if !bytes.Equal(old, unchanged) {
		t.Fatal("lost certificate")
	}
	proc.rejectCandidate = false
	if err := a.apply(cfg); err != nil {
		t.Fatal(err)
	}
	current, _ := os.ReadFile(a.active())
	if bytes.Equal(old, current) || a.mon.health.Expires <= time.Now().Unix() {
		t.Fatal("no renewal")
	}
	prepared, _, err := a.prepare(current)
	if err != nil || !bytes.Equal(prepared, current) {
		t.Fatal("non-idempotent renewal")
	}
}

func writeTestCert(t *testing.T) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "t.example.com"},
		DNSNames:     []string{"t.example.com"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	certPath := filepath.Join(dir, "cert.pem")
	keyPath := filepath.Join(dir, "key.pem")
	writePEM(t, certPath, "CERTIFICATE", der)
	writePEM(t, keyPath, "EC PRIVATE KEY", keyDER)
	return certPath, keyPath
}

func writePEM(t *testing.T, path, blockType string, der []byte) {
	t.Helper()
	var buf bytes.Buffer
	if err := pem.Encode(&buf, &pem.Block{Type: blockType, Bytes: der}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestProbe(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ok" {
			w.WriteHeader(204)
		} else {
			w.WriteHeader(503)
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	tr := srv.Client().Transport
	if probe(ctx, srv.URL+"/ok", tr) < 1 || probe(ctx, srv.URL, tr) != -1 || probe(ctx, "", tr) != 0 || probe(ctx, srv.URL+"/ok", nil) != -1 {
		t.Fatal("incorrect HTTPS health")
	}
}
