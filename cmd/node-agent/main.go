// node-agent polls one panel over HTTPS or a local Unix socket and manages one sing-box runtime.
package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/alireza0/s-ui/config"
	"github.com/alireza0/s-ui/internal/fleet"
	"github.com/alireza0/s-ui/internal/ownership"
)

type runtime interface {
	sample(context.Context, *monitor, string) error
	check(string) error
	start(string) error
	stop() error
	healthy() bool
}
type process struct {
	bin        string
	cmd        *exec.Cmd
	done       chan error
	generation int
	startedAt  time.Time
}

type telemetryProvider interface {
	telemetry(mode string) fleet.SingBoxTelemetry
}

func (p *process) telemetry(mode string) fleet.SingBoxTelemetry {
	running := p.healthy()
	out := fleet.SingBoxTelemetry{Running: running, Mode: mode}
	if !running || p.cmd == nil || p.cmd.Process == nil {
		return out
	}
	stats := &fleet.SingBoxStats{}
	if rss := fleet.ProcessMemoryRSS(p.cmd.Process.Pid); rss > 0 {
		stats.Alloc = rss
	}
	if !p.startedAt.IsZero() {
		if up := time.Since(p.startedAt).Seconds(); up > 0 {
			stats.Uptime = uint32(up)
		}
	}
	out.Stats = stats
	return out
}

func (p *process) check(path string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, p.bin, "check", "-c", path).Run()
}
func (p *process) healthy() bool {
	if p.cmd == nil {
		return false
	}
	select {
	case <-p.done:
		p.cmd = nil
		return false
	default:
		return true
	}
}
func (p *process) start(path string) error {
	if p.healthy() {
		return errors.New("already running")
	}
	cmd := exec.Command(p.bin, "run", "-c", path)
	if err := cmd.Start(); err != nil {
		return err
	}
	p.cmd = cmd
	done := make(chan error, 1)
	p.done = done
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
		p.cmd = nil
		return errors.New("sing-box exited during startup")
	case <-time.After(3 * time.Second):
		p.generation++
		p.startedAt = time.Now()
		return nil
	}
}
func (p *process) stop() error {
	if !p.healthy() {
		return nil
	}
	_ = p.cmd.Process.Signal(os.Interrupt)
	select {
	case <-p.done:
	case <-time.After(5 * time.Second):
		if err := p.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			return err
		}
		<-p.done
	}
	p.cmd = nil
	return nil
}

type agent struct {
	local                                    *localOwner
	mon                                      *monitor
	dir, cert, key, certDir, endpoint, token string
	runtime                                  runtime
	report                                   fleet.Report
	telemetryReq                             *fleet.TelemetryRequest
	http                                     *http.Client
}

func (a *agent) singBoxTelemetry(mode string) fleet.SingBoxTelemetry {
	if tp, ok := a.runtime.(telemetryProvider); ok {
		return tp.telemetry(mode)
	}
	return fleet.SingBoxTelemetry{Running: a.runtime.healthy(), Mode: mode}
}

func (a *agent) collectTelemetry(mode string) {
	if a.telemetryReq == nil || len(a.telemetryReq.Fields) == 0 {
		a.report.Telemetry = nil
		return
	}
	appVer, coreVer := "", ""
	if a.mon != nil && a.mon.health.Capabilities != nil {
		appVer = a.mon.health.Capabilities.Agent
		coreVer = a.mon.health.Capabilities.Kernel
	}
	a.report.Telemetry = fleet.CollectTelemetry(a.telemetryReq.Fields, a.singBoxTelemetry(mode), appVer, coreVer)
}

func (a *agent) telemetryWait(defaultWait time.Duration) time.Duration {
	if a.telemetryReq == nil || len(a.telemetryReq.Fields) == 0 {
		return defaultWait
	}
	sec := a.telemetryReq.IntervalSec
	if sec < 2 {
		sec = 2
	}
	if sec > 10 {
		sec = 10
	}
	return time.Duration(sec) * time.Second
}

var rollbackFailed = errors.New("rollback failed")

func (a *agent) active() string { return filepath.Join(a.dir, "active.json") }

// The active file is the last known good configuration. The candidate never
// replaces it until it has passed check and survived startup.
func (a *agent) apply(cfg fleet.Config) error {
	data, err := cfg.Render(a.cert, a.key)
	if err != nil {
		return err
	}
	if a.mon != nil && !cfg.Empty() {
		var expires int64
		data, expires, err = a.prepare(data)
		if err != nil {
			a.mon.health.CertError = true
			return err
		}
		if err = a.activate(data, false); err != nil {
			return err
		}
		a.mon.health.Expires = expires
		a.mon.health.CertError = false
		return nil
	}
	return a.activate(data, cfg.Empty())
}
func (a *agent) activate(data []byte, empty bool) error {
	var err error
	path := a.active()
	_, statErr := os.Stat(path)
	if statErr != nil && !os.IsNotExist(statErr) {
		return statErr
	}
	if statErr == nil && !empty && a.runtime.healthy() {
		if active, readErr := os.ReadFile(path); readErr == nil && bytes.Equal(data, active) {
			return nil
		}
	}
	candidate := filepath.Join(a.dir, "candidate.json")
	if err = os.WriteFile(candidate, data, 0600); err != nil {
		return err
	}
	defer os.Remove(candidate)
	if !empty {
		if err = a.runtime.check(candidate); err != nil {
			return errors.New("validation failed")
		}
	}
	// Drain after validation, immediately before replacing the serving process.
	if a.mon != nil && a.runtime.healthy() {
		if err = a.runtime.sample(context.Background(), a.mon, a.dir); err != nil {
			return err
		}
	}
	if err = a.runtime.stop(); err != nil {
		return rollbackFailed
	}
	if empty {
		if statErr == nil {
			err = os.Remove(path)
		}
	} else {
		err = a.runtime.start(candidate)
		if err == nil {
			err = os.Rename(candidate, path)
		}
	}
	if err != nil {
		if a.runtime.stop() != nil || (statErr == nil && a.runtime.start(path) != nil) {
			return rollbackFailed
		}
		return errors.New("activation failed; restored previous state")
	}
	return nil
}

func (a *agent) applyBundle(bundle fleet.BundleV2) error {
	data, ids, err := bundle.Render(a.cert, a.key, a.certDir)
	if err != nil {
		return err
	}
	var earliestExpiry int64
	hasCertErr := false
	for _, spec := range bundle.Inbounds {
		if spec.Cert == nil || len(spec.Users) == 0 {
			continue
		}
		var sni string
		if len(spec.Options) > 0 {
			var opts struct {
				TLS struct {
					ServerName string `json:"server_name"`
				} `json:"tls"`
			}
			_ = json.Unmarshal(spec.Options, &opts)
			sni = opts.TLS.ServerName
		}
		var roots *x509.CertPool
		if a.mon != nil {
			roots = a.mon.roots
		}
		exp, certErr := fleet.ValidateManagedCert(spec.Cert.Certificate, spec.Cert.Key, sni, roots)
		if certErr != nil {
			hasCertErr = true
			if a.mon != nil {
				a.mon.health.CertError = true
			}
			return fmt.Errorf("managed certificate invalid for %s: %w", spec.Tag, certErr)
		}
		if earliestExpiry == 0 || exp < earliestExpiry {
			earliestExpiry = exp
		}
	}
	// Inject v2ray_api stats endpoint for traffic accounting.
	if a.mon != nil && !bundle.Empty() {
		var root map[string]any
		if err := json.Unmarshal(data, &root); err == nil {
			names := make([]string, 0, len(ids))
			for name := range ids {
				names = append(names, name)
			}
			root["experimental"] = map[string]any{
				"v2ray_api": map[string]any{
					"listen": statsAddr,
					"stats":  map[string]any{"enabled": true, "users": names},
				},
			}
			if enriched, mErr := json.MarshalIndent(root, "", "  "); mErr == nil {
				data = enriched
			}
		}
	}
	if err := a.activate(data, bundle.Empty()); err != nil {
		return err
	}
	if a.mon != nil {
		a.mon.identities = ids
		a.mon.health.CertError = hasCertErr
		if earliestExpiry > 0 {
			a.mon.health.Expires = earliestExpiry
		}
	}
	return nil
}

func (a *agent) sync(ctx context.Context) error {
	if a.local != nil {
		a.report.Protocol = fleet.ProtocolVersion
	} else {
		a.report.Protocol = fleet.ProtocolVersionV2
	}
	payload, _ := json.Marshal(a.report)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+a.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.http.Do(req)
	if err != nil {
		return errors.New("panel unavailable")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("panel HTTP %d", resp.StatusCode)
	}
	var reply fleet.Response
	if err = json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&reply); err != nil {
		return errors.New("invalid response")
	}
	if reply.Protocol != 0 && reply.Protocol != fleet.ProtocolVersion && reply.Protocol != fleet.ProtocolVersionV2 {
		return errors.New("unsupported panel protocol")
	}
	a.telemetryReq = reply.Telemetry
	if a.local != nil {
		return a.acceptLocal(reply)
	}
	if reply.Epoch != "" || reply.Local != nil {
		return errors.New("unexpected local configuration")
	}
	if reply.Bundle != nil {
		if reply.Bundle.Revision() != reply.Revision {
			return errors.New("revision mismatch")
		}
		if err = a.applyBundle(*reply.Bundle); err != nil {
			a.report.Failure = "apply"
			if errors.Is(err, rollbackFailed) {
				a.report = fleet.Report{Failure: "rollback"}
			}
			return err
		}
		a.report = fleet.Report{Applied: reply.Revision}
		log.Printf("applied v2 revision %.12s", reply.Revision)
		return nil
	}
	if reply.Config == nil {
		if reply.Revision == "" || reply.Revision != a.report.Applied {
			return errors.New("invalid acknowledgement")
		}
		return nil
	}
	if reply.Config.Revision() != reply.Revision {
		return errors.New("revision mismatch")
	}
	if err = a.apply(*reply.Config); err != nil {
		a.report.Failure = "apply"
		if errors.Is(err, rollbackFailed) {
			a.report = fleet.Report{Failure: "rollback"}
		}
		return err
	}
	a.report = fleet.Report{Applied: reply.Revision}
	log.Printf("applied revision %.12s", reply.Revision)
	return nil
}

func newPanelClient(panelURL, panelSocket, panelCA string) (string, *http.Client, error) {
	client := &http.Client{
		Timeout:       20 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	if panelSocket != "" {
		if panelCA != "" {
			return "", nil, errors.New("-panel-ca cannot be used with -panel-socket")
		}
		if !filepath.IsAbs(panelSocket) {
			return "", nil, errors.New("absolute -panel-socket path required")
		}
		if panelURL == "" {
			panelURL = "http://unix/agent/sync"
		}
		u, err := url.Parse(panelURL)
		if err != nil || u.Scheme != "http" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || !strings.HasSuffix(u.Path, "/agent/sync") {
			return "", nil, errors.New("invalid HTTP panel URL for -panel-socket")
		}
		dialer := &net.Dialer{Timeout: 10 * time.Second}
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "unix", panelSocket)
		}
		client.Transport = transport
		return panelURL, client, nil
	}
	u, err := url.Parse(panelURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || !strings.HasSuffix(u.Path, "/agent/sync") {
		return "", nil, errors.New("invalid HTTPS panel URL")
	}
	if panelCA != "" {
		pem, err := os.ReadFile(panelCA)
		if err != nil {
			return "", nil, err
		}
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM(pem) {
			return "", nil, errors.New("invalid panel CA")
		}
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
		client.Transport = transport
	}
	return panelURL, client, nil
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "register" {
		if err := runRegister(os.Args[2:]); err != nil {
			log.Fatal(err)
		}
		return
	}
	version := flag.Bool("v", false, "print agent and release versions")
	var a agent
	a.mon = &monitor{}
	flag.StringVar(&a.mon.name, "cert-name", "", "expected HY2 certificate hostname")
	flag.StringVar(&a.mon.probe, "probe", "", "optional operator-selected HTTPS health URL")
	mode := flag.String("runtime", "external", "sing-box runtime: embedded or external")
	var bin, tokenFile string
	handoff := flag.Bool("handoff", false, "use protected same-host bundle and dedicated state directory")
	panelCA := flag.String("panel-ca", "", "trusted panel CA PEM")
	panelSocket := flag.String("panel-socket", "", "optional local Unix domain socket path for /agent/sync")
	flag.StringVar(&a.dir, "state", "/var/lib/s-ui-agent", "private state directory")
	flag.StringVar(&a.endpoint, "panel", "", "HTTPS URL ending in /agent/sync (or http://... when using -panel-socket)")
	flag.StringVar(&bin, "bin", "/usr/local/bin/sing-box", "sing-box binary")
	flag.StringVar(&a.cert, "cert", "", "local HY2 full chain")
	flag.StringVar(&a.key, "key", "", "local HY2 private key")
	flag.StringVar(&a.certDir, "cert-dir", "", "optional directory containing per-SNI fullchain.pem/privkey.pem")
	flag.StringVar(&tokenFile, "token-file", "/etc/s-ui-agent/token", "node token")
	flag.Parse()
	if *version {
		fmt.Println("S-UI Agent\t", config.GetVersion())
		fmt.Println("Embedded sing-box\t", embeddedCapabilities(false).Kernel)
		if tag := config.GetReleaseTag(); tag != "" {
			fmt.Println("S-UI Release\t", tag)
		}
		return
	}
	endpoint, client, err := newPanelClient(a.endpoint, *panelSocket, *panelCA)
	if err != nil {
		log.Fatal(err)
	}
	a.endpoint = endpoint
	a.http = client

	if !filepath.IsAbs(a.dir) || !filepath.IsAbs(bin) {
		log.Fatal("absolute paths required")
	}
	if err := os.MkdirAll(a.dir, 0700); err != nil {
		log.Fatal(err)
	}
	release, err := ownership.Acquire(os.Getenv("SUI_RUNTIME_LOCK"))
	if err != nil {
		log.Fatal("agent runtime ownership: ", err)
	}
	defer release()
	var proc runtime
	switch *mode {
	case "external":
		proc = &process{bin: bin}
	case "embedded":
		proc = &embedded{}
	default:
		log.Fatal("unknown runtime")
	}
	if *handoff {
		var b fleet.LocalBundle
		if err = fleet.ReadState(a.dir, "bundle.json", &b); err != nil {
			log.Fatal(err)
		}
		if b.Lock == "" || b.Lock != os.Getenv("SUI_RUNTIME_LOCK") || b.Epoch == "" {
			log.Fatal("invalid handoff lock or epoch")
		}
		if _, e := os.Stat(filepath.Join(a.dir, "sealed.json")); !os.IsNotExist(e) {
			log.Fatal("handoff sealed or unreadable")
		}
		if _, err = os.Stat(filepath.Join(a.dir, "usage.json")); err != nil {
			log.Fatal("missing handoff ledger")
		}
		a.local = &localOwner{bundle: b}
		a.token = b.Token
	} else {
		if _, e := os.Stat(filepath.Join(a.dir, "bundle.json")); !os.IsNotExist(e) {
			log.Fatal("use a separate state directory for a local handoff")
		}
		secret, err := os.ReadFile(tokenFile)
		if err != nil {
			log.Fatal(err)
		}
		a.token = strings.TrimSpace(string(secret))
	}
	if len(a.token) != 43 {
		log.Fatal("invalid token")
	}
	a.mon.totals, err = readUsage(a.dir)
	if err != nil {
		log.Fatal(err)
	}
	localCert := a.cert != "" && a.key != "" && a.mon.name != ""
	if *mode == "embedded" {
		a.mon.health.Capabilities = embeddedCapabilities(localCert)
	} else {
		a.mon.health.Capabilities = inspectKernel(bin, localCert)
	}
	a.runtime = proc
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if *handoff {
		if err := a.runLocal(ctx); err != nil {
			log.Fatal(err)
		}
		return
	}
	defer func() {
		// Persist the tail locally even if the panel is offline. Its next
		// successful poll will deduplicate the cumulative sample.
		if proc.healthy() {
			if err := proc.sample(context.Background(), a.mon, a.dir); err != nil {
				log.Print("final traffic sample failed: ", err)
			}
		}
		_ = a.runtime.stop()
	}()
	for {
		if _, err = os.Stat(a.active()); err == nil && !a.runtime.healthy() {
			a.report.Applied = ""
			if a.runtime.start(a.active()) != nil {
				a.report.Failure = "rollback"
				log.Print("failed to restore active config")
			}
		}
		a.observe(ctx)
		a.collectTelemetry(*mode)
		prev := a.report.Applied
		err = a.sync(ctx)
		if err != nil {
			log.Print(err)
		}
		wait := 20 * time.Second
		if err == nil {
			if prev != a.report.Applied {
				wait = time.Second
			} else {
				wait = a.telemetryWait(wait)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}
