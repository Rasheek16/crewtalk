//go:build darwin

package install

import (
	"errors"
	"html"
	"os"
	"path/filepath"
	"strings"

	"github.com/Rasheek16/peerchirp/internal/config"
	"github.com/Rasheek16/peerchirp/internal/sysx"
)

const launchLabel = "io.github.peerchirp"

// Launcher has no part on macOS: launchd starts peerchirp itself.
func Launcher(exe string) string { return exe }

func plistPath() string {
	return sysx.HomeFile("Library", "LaunchAgents", launchLabel+".plist")
}

// EnableAutostart writes a LaunchAgent that starts the PeerChirp daemon when
// the person logs in. launchd gives it a bare PATH, so the PATH of the
// terminal that ran setup goes with it: that is where the agents are.
func EnableAutostart(exe string) (string, error) {
	args := []string{exe}
	if os.Getenv("PEERCHIRP_HOME") != "" {
		args = append(args, "--home", config.Home())
	}
	args = append(args, "daemon")
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>` + launchLabel + `</string>
  <key>ProgramArguments</key>
  <array>
`)
	for _, a := range args {
		b.WriteString("    <string>" + html.EscapeString(a) + "</string>\n")
	}
	b.WriteString(`  </array>
  <key>EnvironmentVariables</key>
  <dict>
    <key>PATH</key><string>` + html.EscapeString(os.Getenv("PATH")) + `</string>
  </dict>
  <key>RunAtLoad</key><true/>
  <key>ProcessType</key><string>Background</string>
</dict>
</plist>
`)
	p := plistPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return "", err
	}
	return p, config.WriteFileAtomic(p, []byte(b.String()), 0o644)
}

// DisableAutostart removes the LaunchAgent.
func DisableAutostart() error {
	if err := os.Remove(plistPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// AutostartEnabled reports whether the LaunchAgent exists.
func AutostartEnabled() bool {
	_, err := os.Stat(plistPath())
	return err == nil
}
