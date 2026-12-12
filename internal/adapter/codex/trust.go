package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// pluginHook is one entry of Codex's hooks/list answer.
type pluginHook struct {
	Key         string `json:"key"`
	Command     string `json:"command"`
	CurrentHash string `json:"currentHash"`
	Enabled     bool   `json:"enabled"`
	PluginID    string `json:"pluginId"`
	TrustStatus string `json:"trustStatus"`
}

// TrustPluginHooks marks the PeerChirp plugin's hooks trusted in Codex, so
// Codex runs them without first asking the person to review them. It goes
// through Codex's own app-server (hooks/list, then config/batchWrite), which
// records the trust in the user's config.toml exactly as Codex's review
// screen does. Only hooks of the PeerChirp plugin whose command runs selfExe
// are trusted; a hook the person turned off stays off. It returns how many
// hooks it trusted.
func TrustPluginHooks(ctx context.Context, selfExe string) (int, error) {
	exe, err := Executable()
	if err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	home, _ := os.UserHomeDir()
	c, err := startAppServer(ctx, exe, home, nil, nil, declineAll(nil))
	if err != nil {
		return 0, err
	}
	defer c.close()
	hooks, err := listPluginHooks(ctx, c, home)
	if err != nil {
		return 0, err
	}
	var edits []any
	for _, h := range hooks {
		if !ours(h, selfExe) || h.TrustStatus == "trusted" || !h.Enabled {
			continue
		}
		edits = append(edits, map[string]any{
			"keyPath":       "hooks.state." + quoteKey(h.Key),
			"value":         map[string]any{"enabled": true, "trusted_hash": h.CurrentHash},
			"mergeStrategy": "upsert",
		})
	}
	if len(edits) == 0 {
		return 0, nil
	}
	if _, err := c.call(ctx, "config/batchWrite", map[string]any{"edits": edits, "reloadUserConfig": true}); err != nil {
		return 0, fmt.Errorf("saving the trust in Codex's settings: %w", err)
	}
	return len(edits), nil
}

// UntrustedPluginHooks lists the PeerChirp hooks Codex would ask the person
// to review before running.
func UntrustedPluginHooks(ctx context.Context, selfExe string) ([]string, error) {
	exe, err := Executable()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	home, _ := os.UserHomeDir()
	c, err := startAppServer(ctx, exe, home, nil, nil, declineAll(nil))
	if err != nil {
		return nil, err
	}
	defer c.close()
	hooks, err := listPluginHooks(ctx, c, home)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, h := range hooks {
		if ours(h, selfExe) && h.Enabled && h.TrustStatus != "trusted" {
			out = append(out, h.Key)
		}
	}
	return out, nil
}

func listPluginHooks(ctx context.Context, c *rpcClient, cwd string) ([]pluginHook, error) {
	raw, err := c.call(ctx, "hooks/list", map[string]any{"cwds": []string{cwd}})
	if err != nil {
		return nil, fmt.Errorf("listing Codex hooks: %w", err)
	}
	var l struct {
		Data []struct {
			Hooks []pluginHook `json:"hooks"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &l); err != nil {
		return nil, fmt.Errorf("reading Codex's hook list: %w", err)
	}
	seen := map[string]bool{}
	var out []pluginHook
	for _, d := range l.Data {
		for _, h := range d.Hooks {
			if h.PluginID == PluginID && !seen[h.Key] {
				seen[h.Key] = true
				out = append(out, h)
			}
		}
	}
	return out, nil
}

// ours reports whether a hook is the PeerChirp plugin's and runs this
// PeerChirp binary, so a plugin cache someone else changed is never trusted.
func ours(h pluginHook, selfExe string) bool {
	if h.PluginID != PluginID || selfExe == "" {
		return false
	}
	cmd, want := filepath.ToSlash(h.Command), filepath.ToSlash(selfExe)
	if runtime.GOOS == "windows" {
		cmd, want = strings.ToLower(cmd), strings.ToLower(want)
	}
	// The plugin writes the program bare, or quoted for the hook's shell:
	// "..." or '...', after PowerShell's call operator.
	cmd = strings.TrimLeft(strings.TrimPrefix(cmd, "& "), `"'`)
	for _, w := range []string{want, strings.ReplaceAll(want, "'", "''")} {
		for _, end := range []string{" ", `" `, "' "} {
			if strings.HasPrefix(cmd, w+end) {
				return true
			}
		}
	}
	return false
}

// quoteKey quotes one segment of a Codex config key path.
func quoteKey(k string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(k) + `"`
}
