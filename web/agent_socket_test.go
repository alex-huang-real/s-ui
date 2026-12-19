package web

import (
	"bytes"
	"context"
	"github.com/alireza0/s-ui/logger"
	"github.com/op/go-logging"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAgentSocketServer(t *testing.T) {
	logger.InitLogger(logging.ERROR)
	dir := t.TempDir()
	sockPath := filepath.Join(dir, "agent.sock")

	s := NewServer()
	if err := s.startAgentSocket("/app/", sockPath); err != nil {
		t.Fatalf("startAgentSocket: %v", err)
	}
	t.Cleanup(func() {
		if err := s.stopAgentSocket(); err != nil {
			t.Errorf("stopAgentSocket: %v", err)
		}
	})

	// Second start on an active socket must fail without clobbering it.
	if err := s.startAgentSocket("/app/", sockPath); err == nil {
		t.Fatal("expected error when socket is already in use")
	}

	dialer := &net.Dialer{Timeout: 5 * time.Second}
	client := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return dialer.DialContext(ctx, "unix", sockPath)
			},
		},
	}

	// Both /agent/sync and <baseURL>agent/sync should route to AgentSync (which returns 401 without a token).
	for _, url := range []string{"http://unix/agent/sync", "http://unix/app/agent/sync"} {
		resp, err := client.Post(url, "application/json", bytes.NewReader([]byte(`{}`)))
		if err != nil {
			t.Fatalf("POST %s: %v", url, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("POST %s status = %d, want 401", url, resp.StatusCode)
		}
	}

	// Non-agent routes must not be exposed on the Unix socket.
	resp, err := client.Get("http://unix/app/api/inbounds")
	if err != nil {
		t.Fatalf("GET non-agent route: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET non-agent route status = %d, want 404", resp.StatusCode)
	}

	if err := s.stopAgentSocket(); err != nil {
		t.Fatalf("stopAgentSocket: %v", err)
	}
	if _, err := os.Lstat(sockPath); !os.IsNotExist(err) {
		t.Fatalf("socket file still exists after stop: %v", err)
	}
}

func TestListenAgentSocketRejectsInvalidPaths(t *testing.T) {
	if _, err := listenAgentSocket("relative.sock"); err == nil {
		t.Fatal("expected error for relative socket path")
	}

	regular := filepath.Join(t.TempDir(), "not-a-socket")
	if err := os.WriteFile(regular, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := listenAgentSocket(regular); err == nil {
		t.Fatal("expected error when path exists and is not a socket")
	}
}
