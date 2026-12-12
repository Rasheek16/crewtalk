//go:build !windows && !darwin

package install

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Rasheek16/peerchirp/internal/config"
	"github.com/Rasheek16/peerchirp/internal/sysx"
)

// Launcher has no part here: the desktop session starts peerchirp itself.
func Launcher(exe string) string { return exe }

func autostartDir() string {
	if d := os.Getenv("XDG_CONFIG_HOME"); d != "" {
		return filepath.Join(d, "autostart")
	}
	return sysx.HomeFile(".config", "autostart")
}

func desktopFile() string { return filepath.Join(autostartDir(), "peerchirp.desktop") }

func scriptFile() string { return config.Path("autostart.sh") }

// shq quotes a word for sh.
func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// EnableAutostart adds PeerChirp to the desktop session's autostart folder
// (the freedesktop.org standard GNOME, KDE and most others follow), through
// a small script that restores the PATH of the terminal that ran setup,
// which is where the agents are. Without a desktop session, as in WSL or
// over SSH, nothing reads that folder; the agents start PeerChirp when they
// first use it.
func EnableAutostart(exe string) (string, error) {
	script := scriptFile()
	if strings.ContainsAny(script, "\"`$\\%\n") {
		return "", fmt.Errorf("cannot start PeerChirp at login from %s: the path has characters the autostart entry cannot hold", script)
	}
	run := shq(exe)
	if os.Getenv("PEERCHIRP_HOME") != "" {
		run += " --home " + shq(config.Home())
	}
	body := "#!/bin/sh\n# Written by `peerchirp setup`; removed by `peerchirp uninstall`.\nPATH=" + shq(os.Getenv("PATH")) + "\nexport PATH\nexec " + run + " start\n"
	if err := config.WriteFileAtomic(script, []byte(body), 0o700); err != nil {
		return "", err
	}
	entry := "[Desktop Entry]\nType=Application\nName=PeerChirp\nComment=Lets your AI coding agents message each other\nExec=/bin/sh \"" + script + "\"\nTerminal=false\nNoDisplay=true\nX-GNOME-Autostart-enabled=true\n"
	if err := os.MkdirAll(autostartDir(), 0o755); err != nil {
		return "", err
	}
	return desktopFile(), config.WriteFileAtomic(desktopFile(), []byte(entry), 0o644)
}

// DisableAutostart removes the autostart entry and its script.
func DisableAutostart() error {
	for _, p := range []string{desktopFile(), scriptFile()} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// AutostartEnabled reports whether the autostart entry exists.
func AutostartEnabled() bool {
	_, err := os.Stat(desktopFile())
	return err == nil
}
