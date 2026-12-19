package service

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"time"

	"github.com/alireza0/s-ui/logger"
	"github.com/alireza0/s-ui/util/common"
)

const (
	releaseDownloadPath = "/" + releaseRepository + "/releases/download/"
	releaseDownloadURL  = "https://github.com" + releaseDownloadPath
	// The unit install.sh writes. Upgrading in place only makes sense for the
	// installation that unit runs; anything else was set up by hand.
	systemdUnit = "s-ui.service"
	// Well above the size of a release archive, so a broken or hostile answer
	// cannot fill the disk.
	maxArchiveSize = 512 << 20
)

var upgrading atomic.Bool

// updateMethod tells a container, the systemd service install.sh sets up, and
// everything else apart.
func updateMethod() string {
	if runtime.GOOS != "linux" {
		return UpdateManual
	}
	// Only the image runtimes: an LXC or nspawn guest sets $container too, and
	// install.sh inside one runs under systemd like anywhere else.
	switch os.Getenv("container") {
	case "docker", "podman":
		return UpdateDocker
	}
	for _, marker := range []string{"/.dockerenv", "/run/.containerenv"} {
		if _, err := os.Stat(marker); err == nil {
			return UpdateDocker
		}
	}
	if runsAsSystemdUnit() {
		if _, err := exec.LookPath("systemd-run"); err == nil {
			return UpdateSystemd
		}
	}
	return UpdateManual
}

// runsAsSystemdUnit reports whether this process lives in s-ui.service's
// cgroup, which is the one the restart below acts on.
func runsAsSystemdUnit() bool {
	f, err := os.Open("/proc/self/cgroup")
	if err != nil {
		return false
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		if strings.HasSuffix(scanner.Text(), "/"+systemdUnit) {
			return true
		}
	}
	return false
}

// releaseArch names the archive built for this binary, as release.yml does.
func releaseArch() (string, error) {
	switch runtime.GOARCH {
	case "amd64", "arm64", "386", "s390x":
		return runtime.GOARCH, nil
	case "arm":
		goarm := "7"
		if info, ok := debug.ReadBuildInfo(); ok {
			for _, s := range info.Settings {
				// Go 1.22 may append ",softfloat" or ",hardfloat".
				if s.Key == "GOARM" && s.Value != "" {
					goarm = s.Value[:1]
				}
			}
		}
		return "armv" + goarm, nil
	}
	return "", common.NewErrorf("no release is built for %s", runtime.GOARCH)
}

// Upgrade verifies the newest custom release while the panel is running and
// schedules installation in a transient systemd unit that survives its stop.
func (s *UpdateService) Upgrade() error {
	info := s.checkUpdate(true)
	if err := info.canUpgrade(); err != nil {
		return err
	}
	if !upgrading.CompareAndSwap(false, true) {
		return common.NewError("an update is already running")
	}
	defer upgrading.Store(false)
	return s.upgradeTo(info.tag)
}

func (info UpdateInfo) canUpgrade() error {
	switch info.Status {
	case updateNoRelease:
		return common.NewError("no published release for the current channel found in ", releaseRepository)
	case updateCheckFailed:
		return common.NewError("unable to check for a custom release in ", releaseRepository)
	}
	if !info.HasUpdate {
		return common.NewError("already on the latest custom release")
	}
	if info.Method != UpdateSystemd {
		return common.NewError("this installation cannot be updated from the panel")
	}
	return nil
}

func (s *UpdateService) upgradeTo(tag string) error {
	if !releaseTagPattern.MatchString(tag) {
		return common.NewError("unexpected custom release tag: ", tag)
	}

	arch, err := releaseArch()
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return err
	}
	// Next to the binary, so the final rename stays on one filesystem.
	stage, err := os.MkdirTemp(filepath.Dir(exe), ".update-")
	if err != nil {
		return err
	}
	scheduled := false
	defer func() {
		if !scheduled {
			os.RemoveAll(stage)
		}
	}()

	archiveName := "s-ui-linux-" + arch + ".tar.gz"
	base := releaseDownloadURL + tag + "/"
	sums, err := downloadText(base + "SHA256SUMS")
	if err != nil {
		return common.NewError("unable to fetch checksums: ", err)
	}
	expected := checksumFor(sums, archiveName)
	if expected == "" {
		return common.NewError("no checksum published for ", archiveName)
	}
	archive := filepath.Join(stage, archiveName)
	actual, err := downloadFile(base+archiveName, archive)
	if err != nil {
		return common.NewError("unable to download ", archiveName, ": ", err)
	}
	if actual != expected {
		return common.NewError("checksum mismatch for ", archiveName)
	}
	logger.Info("downloaded and verified ", archiveName, " ", tag)

	if err := extractRelease(archive, stage); err != nil {
		return common.NewError("unable to extract ", archiveName, ": ", err)
	}
	if err := checkManagementScript(filepath.Join(stage, "s-ui.sh")); err != nil {
		return err
	}
	newBin := filepath.Join(stage, "sui")
	if err := checkBinary(newBin, tag); err != nil {
		return err
	}

	if err := scheduleUpgrade(newBin, exe, filepath.Join(stage, "s-ui.sh")); err != nil {
		return err
	}
	scheduled = true
	return nil
}

func releaseAssetRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return common.NewError("too many release asset redirects")
	}
	if req.URL.Scheme == "https" {
		switch req.URL.Host {
		case "github.com":
			if strings.HasPrefix(req.URL.Path, releaseDownloadPath) && path.Clean(req.URL.Path) == req.URL.Path {
				return nil
			}
		case "release-assets.githubusercontent.com", "objects.githubusercontent.com", "github-releases.githubusercontent.com":
			return nil
		}
	}
	return common.NewError("unexpected release asset redirect host: ", req.URL.Host)
}

func downloadText(url string) (string, error) {
	client := &http.Client{Timeout: 30 * time.Second, CheckRedirect: releaseAssetRedirect}
	resp, err := client.Get(url)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", common.NewErrorf("unexpected status code %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return string(body), err
}

// downloadFile saves url to dst and returns its SHA-256.
func downloadFile(url, dst string) (string, error) {
	client := &http.Client{Timeout: 10 * time.Minute, CheckRedirect: releaseAssetRedirect}
	resp, err := client.Get(url)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", common.NewErrorf("unexpected status code %d", resp.StatusCode)
	}
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, maxArchiveSize+1))
	if err != nil {
		return "", err
	}
	if n > maxArchiveSize {
		return "", common.NewError("archive is too large")
	}
	return hex.EncodeToString(h.Sum(nil)), f.Close()
}

// checksumFor finds name in a sha256sum listing, with or without the * a
// binary entry carries.
func checksumFor(sums, name string) string {
	for _, line := range strings.Split(sums, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && strings.TrimPrefix(fields[1], "*") == name {
			return strings.ToLower(fields[0])
		}
	}
	return ""
}

// extractRelease takes the three files a release ships from its s-ui/
// directory and ignores everything else, so no entry name can reach a path
// outside dst.
func extractRelease(archive, dst string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()

	wanted := map[string]os.FileMode{"sui": 0755, "s-ui.sh": 0755, systemdUnit: 0644}
	found := make(map[string]bool)
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		dir, name := path.Split(strings.TrimPrefix(path.Clean(hdr.Name), "./"))
		mode, ok := wanted[name]
		if dir != "s-ui/" || !ok {
			continue
		}
		out, err := os.OpenFile(filepath.Join(dst, name), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, io.LimitReader(tr, maxArchiveSize))
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
		found[name] = true
	}
	if !found["sui"] {
		return common.NewError("no s-ui/sui in the archive")
	}
	return nil
}

func checkManagementScript(filename string) error {
	f, err := os.Open(filename)
	if err != nil {
		return common.NewError("unable to open the packaged management script: ", err)
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		if scanner.Text() == "readonly SUI_RELEASE_REPOSITORY='"+releaseRepository+"'" {
			return nil
		}
	}
	return common.NewError("the packaged management script does not use the custom release channel")
}

// Check that the executable runs on this host and was built for this release.
func checkBinary(bin, tag string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "-v").CombinedOutput()
	if err != nil {
		return common.NewError("the new binary does not run on this server: ", err)
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "S-UI Release\t") && strings.TrimSpace(strings.TrimPrefix(line, "S-UI Release\t")) == tag {
			return nil
		}
	}
	return common.NewError("the new binary does not identify itself as release ", tag)
}

// The staged executable owns the upgrade and its staging directory after
// scheduling. The timer lets the API respond before the service is stopped.
func scheduleUpgrade(newBin, installed, manager string) error {
	for _, arg := range []string{newBin, installed, manager} {
		if strings.ContainsAny(arg, "$%\n\r") {
			return common.NewError("unsupported upgrade path: ", arg)
		}
	}
	args := []string{
		"--on-active=2s", "--timer-property=AccuracySec=1s", "--timer-property=RemainAfterElapse=no", "--collect",
		"--unit", "s-ui-update",
		"--description", "s-ui panel update",
		newBin, "apply-upgrade", "systemd", installed, manager, "cleanup-stage",
	}
	out, err := exec.Command("systemd-run", args...).CombinedOutput()
	if err != nil {
		return common.NewError("unable to schedule the restart: ", err, " ", strings.TrimSpace(string(out)))
	}
	logger.Info("custom release upgrade scheduled")
	return nil
}
