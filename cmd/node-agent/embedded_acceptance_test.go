//go:build with_quic && with_utls

package main

import (
	"bytes"
	"context"
	"crypto/x509"
	"github.com/alireza0/s-ui/internal/fleet"
	"net"
	"os"
	"testing"
)

func TestEmbeddedBoxAcceptance(t *testing.T) {
	runBoxAcceptance(t, "", &embedded{})
}

func TestEmbeddedCertificateRotation(t *testing.T) {
	l, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.LocalAddr().(*net.UDPAddr).Port
	l.Close()
	cfg := fleet.Config{SNI: "t.example.com", RealityPort: 443, HYPort: port, HY2: []fleet.User{{Name: "client-1", Password: "fixture"}}}
	e := &embedded{}
	defer e.stop()
	a := agent{runtime: e, dir: t.TempDir(), mon: &monitor{name: "t.example.com", roots: x509.NewCertPool()}}
	trust := func(path string) {
		data, err := os.ReadFile(path)
		if err != nil || !a.mon.roots.AppendCertsFromPEM(data) {
			t.Fatal("certificate fixture")
		}
	}
	a.cert, a.key = writeTestCert(t)
	trust(a.cert)
	data, err := cfg.Render(a.cert, a.key)
	if err != nil {
		t.Fatal(err)
	}
	// Bind only on loopback. Rotation reuses the active file, just like .4.
	data = bytes.ReplaceAll(data, []byte("0.0.0.0"), []byte("127.0.0.1"))
	data, _, err = a.prepare(data)
	if err != nil {
		t.Fatal(err)
	}
	if err = a.activate(data, false); err != nil {
		t.Fatal(err)
	}
	cert, key := writeTestCert(t)
	a.cert = cert
	trust(cert)
	a.observe(context.Background())
	if !a.mon.health.CertError || !e.healthy() || e.generation != 1 {
		t.Fatal("partial replacement disrupted service")
	}
	a.key = key
	a.observe(context.Background())
	a.observe(context.Background())
	if a.mon.health.CertError || !a.mon.health.StatsOK || e.generation != 2 {
		t.Fatal("expected a single reload", e.generation)
	}
}
