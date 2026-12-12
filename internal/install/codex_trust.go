package install

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/Rasheek16/peerchirp/internal/adapter/codex"
	"github.com/Rasheek16/peerchirp/internal/config"
)

// CodexConfigPath is Codex's own settings file.
func CodexConfigPath() string { return filepath.Join(codex.Home(), "config.toml") }

// removeCodexHookTrust deletes the review records Codex keeps for the
// PeerChirp plugin's hooks: the [hooks.state."peerchirp@peerchirp:…"] tables
// setup wrote when it trusted them. Codex leaves them behind when the plugin
// is removed. Every other line of the file stays as it was.
func removeCodexHookTrust(path string) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	out, n := withoutHookTrust(string(b), codex.PluginID)
	if n == 0 {
		return nil
	}
	if err := backup(path); err != nil {
		return err
	}
	mode := os.FileMode(0o600)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	}
	return config.WriteFileAtomic(path, []byte(out), mode)
}

// withoutHookTrust removes the hook review entries of one plugin from a Codex
// config.toml and reports how many it removed. It understands the forms a
// hook entry can take: its own table ([hooks.state."<plugin>:…"]), a line in
// a [hooks.state] table, and a dotted key in [hooks] or at the top level.
// Lines inside multi-line strings are never touched.
func withoutHookTrust(text, pluginID string) (string, int) {
	prefix := `hooks.state."` + pluginID + `:`
	var b strings.Builder
	table, skipping, inString, n := "", false, "", 0
	for _, line := range strings.SplitAfter(text, "\n") {
		t := strings.TrimSpace(line)
		if inString != "" {
			if strings.Count(line, inString)%2 == 1 {
				inString = ""
			}
			b.WriteString(line)
			continue
		}
		switch {
		case strings.HasPrefix(t, "["):
			table = strings.TrimSpace(strings.Trim(stripComment(t), "[]"))
			skipping = strings.HasPrefix(squeeze(table), prefix)
			if skipping {
				n++
				continue
			}
		case skipping && !strings.HasPrefix(t, "#"):
			continue // the removed table's keys, and the blank line after it
		case t != "" && !strings.HasPrefix(t, "#"):
			if key, _, ok := strings.Cut(t, "="); ok {
				full := squeeze(strings.TrimSpace(key))
				if table != "" {
					full = squeeze(table) + "." + full
				}
				if strings.HasPrefix(full, prefix) {
					n++
					continue
				}
			}
			for _, q := range []string{`"""`, `'''`} {
				if strings.Count(line, q)%2 == 1 {
					inString = q
					break
				}
			}
		}
		b.WriteString(line)
	}
	return b.String(), n
}

// squeeze drops the spaces TOML allows around the dots of a key path.
func squeeze(key string) string {
	parts := strings.Split(key, ".")
	for i, p := range parts {
		parts[i] = strings.TrimSpace(p)
	}
	return strings.Join(parts, ".")
}

// stripComment removes a comment after a table header.
func stripComment(header string) string {
	if i := strings.LastIndex(header, "]"); i >= 0 {
		return header[:i+1]
	}
	return header
}

// UninstallTargets lists the agents PeerChirp's plugin, or an earlier
// version's setup, is installed in. It looks at the agents' own files, not
// for their programs: an agent whose program is not found (moved, or not on
// PATH) still gets its plugin removed.
func UninstallTargets() []string {
	var out []string
	for _, a := range Agents {
		if Installed(a) || LegacyInstalled(a) {
			out = append(out, a)
		}
	}
	return out
}
