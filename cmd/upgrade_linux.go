package cmd

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/alireza0/s-ui/config"
)

type upgradeService struct{ init string }

func (s upgradeService) control(action string) error {
	var command *exec.Cmd
	if s.init == "systemd" {
		command = exec.Command("systemctl", action, "s-ui.service")
	} else {
		command = exec.Command("rc-service", "s-ui", action)
	}
	if out, err := command.CombinedOutput(); err != nil {
		return fmt.Errorf("%s s-ui: %w %s", action, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (s upgradeService) databasePath(binary string) (string, error) {
	var data []byte
	var err error
	if s.init == "systemd" {
		data, err = exec.Command("systemctl", "show", "s-ui.service", "--property=MainPID", "--value").Output()
	} else {
		data, err = os.ReadFile("/run/s-ui.pid")
	}
	if err != nil {
		return "", fmt.Errorf("identifying the running s-ui service: %w", err)
	}
	pid := strings.TrimSpace(string(data))
	number, err := strconv.Atoi(pid)
	if err != nil || number < 1 {
		return "", errors.New("s-ui must be running so the upgrade can find its SQLite database")
	}
	installed, err := os.Stat(binary)
	if err != nil {
		return "", err
	}
	pids := []string{pid}
	if s.init == "openrc" {
		children, _ := os.ReadFile(filepath.Join("/proc", pid, "task", pid, "children"))
		pids = append(pids, strings.Fields(string(children))...)
	}
	for _, candidate := range pids {
		process := filepath.Join("/proc", candidate)
		image, err := os.Stat(filepath.Join(process, "exe"))
		if err == nil && os.SameFile(installed, image) {
			return databasePathFromProcess(process)
		}
	}
	return "", errors.New("the running s-ui service does not match the executable selected for upgrade")
}

func databasePathFromProcess(process string) (string, error) {
	environment, err := os.ReadFile(filepath.Join(process, "environ"))
	if err != nil {
		return "", err
	}
	var folder string
	for _, item := range strings.Split(string(environment), "\x00") {
		if value, ok := strings.CutPrefix(item, "SUI_DB_FOLDER="); ok {
			folder = value
			break
		}
	}
	if folder == "" {
		command, err := os.ReadFile(filepath.Join(process, "cmdline"))
		if err != nil {
			return "", err
		}
		arg0, _, _ := strings.Cut(string(command), "\x00")
		if arg0 == "" {
			return "", errors.New("unable to read the running service executable path")
		}
		folder = filepath.Join(filepath.Dir(arg0), "db")
	}
	if !filepath.IsAbs(folder) {
		cwd, err := os.Readlink(filepath.Join(process, "cwd"))
		if err != nil {
			return "", err
		}
		folder = filepath.Join(cwd, folder)
	}
	return filepath.EvalSymlinks(filepath.Join(folder, config.GetName()+".db"))
}

func lockUpgrade(path string) (func(), error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		file.Close()
		return nil, fmt.Errorf("unable to lock the installation for upgrade: %w", err)
	}
	return func() { file.Close() }, nil
}

func setUpgradeFileMetadata(path string, info os.FileInfo) error {
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		if err := os.Chown(path, int(stat.Uid), int(stat.Gid)); err != nil {
			return err
		}
	}
	return os.Chmod(path, info.Mode().Perm())
}
