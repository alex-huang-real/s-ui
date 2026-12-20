package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
)

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0750); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".s-ui-agent-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Chmod(perm); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func chownAgentIfExists(paths ...string) {
	u, err := user.Lookup("s-ui-agent")
	if err != nil {
		return
	}
	uid, err1 := strconv.Atoi(u.Uid)
	gid, err2 := strconv.Atoi(u.Gid)
	if err1 != nil || err2 != nil {
		return
	}
	for _, p := range paths {
		_ = os.Chown(p, uid, gid)
	}
}

func startAgentService() error {
	if _, err := exec.LookPath("systemctl"); err == nil {
		if _, statErr := os.Stat("/run/systemd/system"); statErr == nil {
			cmd := exec.Command("systemctl", "enable", "--now", "s-ui-agent.service")
			cmd.Stdout = os.Stdout
			cmd.Stderr = os.Stderr
			return cmd.Run()
		}
	}
	if _, err := exec.LookPath("rc-service"); err == nil {
		_ = exec.Command("rc-update", "add", "s-ui-agent", "default").Run()
		cmd := exec.Command("rc-service", "s-ui-agent", "restart")
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		return cmd.Run()
	}
	return errors.New("neither systemd nor OpenRC found to start s-ui-agent")
}

func runRegister(args []string) error {
	fs := flag.NewFlagSet("register", flag.ContinueOnError)
	panel := fs.String("panel", "", "HTTPS URL ending in /agent/sync (or http://... when using -panel-socket)")
	panelSocket := fs.String("panel-socket", "", "optional local Unix domain socket path for /agent/sync")
	panelCA := fs.String("panel-ca", "", "optional trusted panel CA PEM")
	token := fs.String("token", "", "43-character node token from panel")
	tokenFile := fs.String("token-file", "/etc/s-ui-agent/token", "destination path for node token")
	envFile := fs.String("env-file", "/etc/s-ui-agent/agent.env", "destination path for systemd/OpenRC environment file")
	runtimeMode := fs.String("runtime", "embedded", "sing-box runtime: embedded or external")
	cert := fs.String("cert", "", "optional local HY2 full chain PEM path")
	key := fs.String("key", "", "optional local HY2 private key PEM path")
	certName := fs.String("cert-name", "", "optional expected HY2 certificate hostname")
	certDir := fs.String("cert-dir", "", "optional directory containing per-SNI fullchain.pem/privkey.pem")
	probeURL := fs.String("probe", "", "optional operator-selected HTTPS health URL")
	start := fs.Bool("start", false, "enable and start s-ui-agent service after writing config")

	if err := fs.Parse(args); err != nil {
		return err
	}
	tok := strings.TrimSpace(*token)
	if len(tok) != 43 {
		return errors.New("invalid -token: expected 43-character token from panel")
	}
	if *runtimeMode != "embedded" && *runtimeMode != "external" {
		return errors.New("invalid -runtime: expected embedded or external")
	}
	if _, _, err := newPanelClient(*panel, *panelSocket, *panelCA); err != nil {
		return err
	}

	agentArgs := []string{"-runtime", *runtimeMode}
	if *panelSocket != "" {
		agentArgs = append(agentArgs, "-panel-socket", *panelSocket)
		if *panel != "" {
			agentArgs = append(agentArgs, "-panel", *panel)
		}
	} else {
		agentArgs = append(agentArgs, "-panel", *panel)
		if *panelCA != "" {
			agentArgs = append(agentArgs, "-panel-ca", *panelCA)
		}
	}
	if *tokenFile != "/etc/s-ui-agent/token" {
		agentArgs = append(agentArgs, "-token-file", *tokenFile)
	}
	if *cert != "" {
		agentArgs = append(agentArgs, "-cert", *cert)
	}
	if *key != "" {
		agentArgs = append(agentArgs, "-key", *key)
	}
	if *certName != "" {
		agentArgs = append(agentArgs, "-cert-name", *certName)
	}
	if *certDir != "" {
		agentArgs = append(agentArgs, "-cert-dir", *certDir)
	}
	if *probeURL != "" {
		agentArgs = append(agentArgs, "-probe", *probeURL)
	}

	if err := writeFileAtomic(*tokenFile, []byte(tok+"\n"), 0600); err != nil {
		return fmt.Errorf("write token file: %w", err)
	}
	envContent := fmt.Sprintf("AGENT_ARGS=\"%s\"\n", strings.Join(agentArgs, " "))
	if err := writeFileAtomic(*envFile, []byte(envContent), 0640); err != nil {
		return fmt.Errorf("write env file: %w", err)
	}
	chownAgentIfExists(filepath.Dir(*tokenFile), *tokenFile, *envFile)

	fmt.Printf("Registered s-ui-agent:\n  token: %s\n  env:   %s\n", *tokenFile, *envFile)
	if *start {
		if err := startAgentService(); err != nil {
			return err
		}
		fmt.Println("Started s-ui-agent service.")
	} else {
		fmt.Println("Start with: sudo systemctl enable --now s-ui-agent.service")
	}
	return nil
}
