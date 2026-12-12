//go:build windows

package install

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows/registry"
)

// The per-user Run key starts programs when the person signs in. Tests
// point it elsewhere.
var (
	runKey   = `Software\Microsoft\Windows\CurrentVersion\Run`
	runValue = "PeerChirp"
)

// Launcher is the windowless program Windows starts at sign-in: peerchirp.exe
// is a console program, and Windows would open a console window for it.
func Launcher(exe string) string { return filepath.Join(filepath.Dir(exe), "peerchirpw.exe") }

func autostartCommand(exe string) (string, error) {
	l := Launcher(exe)
	if _, err := os.Stat(l); err != nil {
		return "", fmt.Errorf("%s is missing, so PeerChirp cannot start itself at sign-in; reinstall PeerChirp", l)
	}
	cmd := `"` + l + `"`
	if h := os.Getenv("PEERCHIRP_HOME"); h != "" {
		cmd += ` --home "` + h + `"`
	}
	return cmd, nil
}

// EnableAutostart makes Windows start PeerChirp when the person signs in. It
// returns where that is recorded. Turning PeerChirp off under Startup apps in
// Settings or Task Manager still wins: that switch is kept elsewhere and
// PeerChirp never changes it.
func EnableAutostart(exe string) (string, error) {
	cmd, err := autostartCommand(exe)
	if err != nil {
		return "", err
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return "", err
	}
	defer k.Close()
	if err := k.SetStringValue(runValue, cmd); err != nil {
		return "", err
	}
	return `HKEY_CURRENT_USER\` + runKey + ` (` + runValue + `)`, nil
}

// DisableAutostart removes the sign-in entry.
func DisableAutostart() error {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer k.Close()
	if err := k.DeleteValue(runValue); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}

// AutostartEnabled reports whether the sign-in entry exists.
func AutostartEnabled() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	_, _, err = k.GetStringValue(runValue)
	return err == nil
}
