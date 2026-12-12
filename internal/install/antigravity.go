package install

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Rasheek16/peerchirp/internal/adapter/antigravity"
	"github.com/Rasheek16/peerchirp/internal/mcp"
	"github.com/Rasheek16/peerchirp/internal/plugin"
)

// AntigravitySettingsPath is Antigravity's settings file, which holds its
// permission grants and which plugins are turned off.
func AntigravitySettingsPath() string { return filepath.Join(antigravity.ConfigDir(), "config.json") }

// antigravityGrantKeys locate Antigravity's always-allowed permissions.
var antigravityGrantKeys = []string{"userSettings", "globalPermissionGrants", "allow"}

// AntigravityGrants are the Antigravity permissions for the plugin's tools
// that answer a message or read PeerChirp's own state: the tools the Codex
// plugin approves. Without them Antigravity asks before a conversation
// answers another agent. Sending, cancelling and reading another session's
// conversation keep asking.
func AntigravityGrants() []string {
	var out []string
	for _, t := range mcp.PreApproved() {
		out = append(out, "mcp("+plugin.AntigravityServer+"/"+t+")")
	}
	return out
}

func allowAntigravityTools(path string) error {
	return setEntries(path, antigravityGrantKeys, AntigravityGrants(), true)
}

func removeAntigravityTools(path string) error {
	return setEntries(path, antigravityGrantKeys, AntigravityGrants(), false)
}

// AntigravityToolsAllowed reports whether every grant is in Antigravity's
// settings.
func AntigravityToolsAllowed() bool {
	b, err := os.ReadFile(AntigravitySettingsPath())
	if err != nil {
		return false
	}
	var m struct {
		UserSettings struct {
			Grants struct {
				Allow []string `json:"allow"`
			} `json:"globalPermissionGrants"`
		} `json:"userSettings"`
	}
	if json.Unmarshal(b, &m) != nil {
		return false
	}
	have := map[string]bool{}
	for _, g := range m.UserSettings.Grants.Allow {
		have[g] = true
	}
	for _, g := range AntigravityGrants() {
		if !have[g] {
			return false
		}
	}
	return true
}

// antigravityFiles are the plugin's files, relative to its folder.
func antigravityFiles(o plugin.Options) map[string][]byte {
	out := map[string][]byte{}
	for path, b := range plugin.Files(o) {
		if rel, ok := strings.CutPrefix(path, plugin.AntigravityDir+"/"); ok {
			out[rel] = b
		}
	}
	return out
}

// copyAntigravityPlugin writes the plugin into Antigravity's plugin folder,
// where the app finds it without a restart.
func copyAntigravityPlugin(o plugin.Options) error {
	dir := antigravity.PluginDir()
	for rel, b := range antigravityFiles(o) {
		dst := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, b, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// removeAntigravityPlugin deletes the files install wrote, then the folders
// left empty.
func removeAntigravityPlugin() error {
	dir := antigravity.PluginDir()
	var dirs []string
	for rel := range antigravityFiles(plugin.Options{}) {
		if err := os.Remove(filepath.Join(dir, filepath.FromSlash(rel))); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		for d := filepath.Dir(filepath.FromSlash(rel)); d != "."; d = filepath.Dir(d) {
			dirs = append(dirs, filepath.Join(dir, d))
		}
	}
	// Deepest first; os.Remove only removes empty folders.
	sort.Slice(dirs, func(i, j int) bool { return len(dirs[i]) > len(dirs[j]) })
	for _, d := range dirs {
		_ = os.Remove(d)
	}
	_ = os.Remove(dir)
	return nil
}

// antigravityPluginEnabled reports whether the plugin is in Antigravity's
// plugin folder and not turned off in its settings.
func antigravityPluginEnabled() bool {
	if !antigravity.PluginInstalled() {
		return false
	}
	b, err := os.ReadFile(AntigravitySettingsPath())
	if err != nil {
		return true
	}
	var m struct {
		Plugins map[string]struct {
			Enabled *bool `json:"enabled"`
		} `json:"plugins"`
	}
	if json.Unmarshal(b, &m) != nil {
		return true
	}
	if p, ok := m.Plugins[plugin.Name]; ok && p.Enabled != nil {
		return *p.Enabled
	}
	return true
}
