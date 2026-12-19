package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/alireza0/s-ui/internal/fleet"
)

func TestNewPanelClientUnixSocketValidation(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "agent.sock")

	if _, _, err := newPanelClient("", "relative.sock", ""); err == nil {
		t.Fatal("expected error for relative socket path")
	}
	if _, _, err := newPanelClient("", sock, filepath.Join(t.TempDir(), "ca.pem")); err == nil {
		t.Fatal("expected error when combining -panel-socket and -panel-ca")
	}
	if _, _, err := newPanelClient("https://example.org/agent/sync", sock, ""); err == nil {
		t.Fatal("expected error for https URL with -panel-socket")
	}
	if _, _, err := newPanelClient("http://unix/other", sock, ""); err == nil {
		t.Fatal("expected error for URL not ending in /agent/sync")
	}
	ep, client, err := newPanelClient("", sock, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ep != "http://unix/agent/sync" || client == nil {
		t.Fatalf("unexpected endpoint/client: %q %v", ep, client)
	}
}

func TestAgentSyncOverUnixSocket(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "agent.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	defer ln.Close()

	const tok = "0123456789abcdefghijklmnopqrstuvwxyzABCDEFG"
	var gotAuth, gotPath string
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAuth = r.Header.Get("Authorization")
			gotPath = r.URL.Path
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(fleet.Response{
				Protocol: fleet.ProtocolVersion,
				Revision: "rev-1",
			})
		}),
	}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	ep, client, err := newPanelClient("", sock, "")
	if err != nil {
		t.Fatalf("newPanelClient: %v", err)
	}
	a := &agent{
		endpoint: ep,
		token:    tok,
		http:     client,
		report:   fleet.Report{Applied: "rev-1"},
	}
	if err := a.sync(context.Background()); err != nil {
		t.Fatalf("sync over unix socket: %v", err)
	}
	if gotAuth != "Bearer "+tok {
		t.Fatalf("Authorization = %q, want Bearer token", gotAuth)
	}
	if gotPath != "/agent/sync" {
		t.Fatalf("path = %q, want /agent/sync", gotPath)
	}
}
