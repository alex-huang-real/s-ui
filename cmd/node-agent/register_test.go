package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunRegisterHTTPSAndSocket(t *testing.T) {
	const tok = "0123456789abcdefghijklmnopqrstuvwxyzABCDEFG"

	// Remote HTTPS mode.
	dir := t.TempDir()
	tokPath := filepath.Join(dir, "token")
	envPath := filepath.Join(dir, "agent.env")
	err := runRegister([]string{
		"-panel", "https://panel.example.org/app/agent/sync",
		"-token", tok,
		"-token-file", tokPath,
		"-env-file", envPath,
	})
	if err != nil {
		t.Fatalf("runRegister https: %v", err)
	}
	gotTok, err := os.ReadFile(tokPath)
	if err != nil {
		t.Fatalf("read token: %v", err)
	}
	if strings.TrimSpace(string(gotTok)) != tok {
		t.Fatalf("token mismatch: %q", string(gotTok))
	}
	gotEnv, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatalf("read env: %v", err)
	}
	if !strings.Contains(string(gotEnv), "-panel https://panel.example.org/app/agent/sync") {
		t.Fatalf("unexpected env content: %s", string(gotEnv))
	}

	// Same-host Unix socket mode.
	sockDir := t.TempDir()
	sockPath := filepath.Join(sockDir, "agent.sock")
	tokPath2 := filepath.Join(sockDir, "token")
	envPath2 := filepath.Join(sockDir, "agent.env")
	err = runRegister([]string{
		"-panel-socket", sockPath,
		"-token", tok,
		"-token-file", tokPath2,
		"-env-file", envPath2,
	})
	if err != nil {
		t.Fatalf("runRegister socket: %v", err)
	}
	gotEnv2, err := os.ReadFile(envPath2)
	if err != nil {
		t.Fatalf("read env2: %v", err)
	}
	if !strings.Contains(string(gotEnv2), "-panel-socket "+sockPath) {
		t.Fatalf("unexpected socket env content: %s", string(gotEnv2))
	}

	// Invalid token length must fail.
	if err := runRegister([]string{"-panel-socket", sockPath, "-token", "short"}); err == nil {
		t.Fatal("expected error for invalid token length")
	}
}
