// Package install installs PeerChirp's plugins into agents. Every change goes
// through the agent's own plugin command where one exists (`claude plugin`,
// `codex plugin`, `hermes plugins`); Antigravity loads plugins from its
// plugin folder. Settings files that earlier versions
// edited are backed up before PeerChirp removes its own entries from them.
package install

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Rasheek16/peerchirp/internal/adapter/antigravity"
	"github.com/Rasheek16/peerchirp/internal/adapter/claude"
	"github.com/Rasheek16/peerchirp/internal/adapter/codex"
	"github.com/Rasheek16/peerchirp/internal/adapter/hermes"
	"github.com/Rasheek16/peerchirp/internal/config"
	"github.com/Rasheek16/peerchirp/internal/plugin"
	"github.com/Rasheek16/peerchirp/internal/sysx"
)

// Step is one planned or applied change.
type Step struct {
	Agent  string `json:"agent"`
	Action string `json:"action"`
	Detail string `json:"detail"`
	Done   bool   `json:"done"`
	Err    string `json:"error,omitempty"`
}

// Events are the hook events the earlier, settings-file setup used.
var Events = plugin.Events

func hookMarker(provider string) string { return " hook " + provider + " " }

// HookCommand is the command the earlier, settings-file setup ran for a hook.
func HookCommand(exe, provider, event string) string {
	return `"` + filepath.ToSlash(exe) + `" hook ` + provider + " " + event
}

// ClaudeSettingsPath is Claude Code's user settings file.
func ClaudeSettingsPath() string { return filepath.Join(claude.ConfigDir(), "settings.json") }

// CodexHooksPath is Codex's user hooks file.
func CodexHooksPath() string { return filepath.Join(codex.Home(), "hooks.json") }

// PluginRoot is where install writes the plugin tree: a Claude Code and
// Codex marketplace holding the PeerChirp plugins, and the Hermes plugin.
func PluginRoot() string { return config.Path("plugin") }

func options(exe string) plugin.Options {
	// A PeerChirp home chosen with PEERCHIRP_HOME is pinned in the plugins, so
	// agents started without that variable still find the same daemon.
	return plugin.Options{Exe: exe, Home: os.Getenv("PEERCHIRP_HOME"), Windows: runtime.GOOS == "windows"}
}

// Plan lists the changes Install would make, in order.
func Plan(agent, exe string) []Step {
	root := PluginRoot()
	write := Step{Agent: agent, Action: "write plugin", Detail: filepath.Join(root, filepath.FromSlash(dirFor(agent)))}
	switch agent {
	case "claude":
		return []Step{
			write,
			{Agent: agent, Action: "remove earlier setup", Detail: fmt.Sprintf("claude mcp remove peerchirp; PeerChirp hooks in %s (backup kept in %s)", ClaudeSettingsPath(), config.Path("backups"))},
			{Agent: agent, Action: "add marketplace", Detail: "claude plugin marketplace add " + root},
			{Agent: agent, Action: "install plugin", Detail: "claude plugin install " + plugin.ID + " --scope user"},
			{Agent: agent, Action: "allow reply", Detail: fmt.Sprintf("allow PeerChirp's reply tool (%s) in %s, so auto mode cannot stop a session answering (backup kept in %s)", ClaudeReplyRule, ClaudeSettingsPath(), config.Path("backups"))},
		}
	case "codex":
		return []Step{
			write,
			{Agent: agent, Action: "remove earlier setup", Detail: fmt.Sprintf("codex mcp remove peerchirp; PeerChirp hooks in %s (backup kept in %s)", CodexHooksPath(), config.Path("backups"))},
			{Agent: agent, Action: "add marketplace", Detail: "codex plugin marketplace add " + root},
			{Agent: agent, Action: "install plugin", Detail: "codex plugin add " + plugin.ID},
		}
	case "hermes":
		return []Step{
			write,
			{Agent: agent, Action: "remove earlier setup", Detail: fmt.Sprintf("PeerChirp's mcp_servers entry and shell hooks in %s (backup kept in %s)", HermesConfigPath(), config.Path("backups"))},
			{Agent: agent, Action: "install plugin", Detail: "copy to " + hermes.PluginDir()},
			{Agent: agent, Action: "enable plugin", Detail: "hermes plugins enable peerchirp"},
		}
	case "antigravity":
		return []Step{
			write,
			{Agent: agent, Action: "install plugin", Detail: "copy to " + antigravity.PluginDir()},
			{Agent: agent, Action: "allow tools", Detail: fmt.Sprintf("allow PeerChirp's reply and read-only tools (%s) in %s, so a conversation can answer without a prompt (backup kept in %s)", strings.Join(AntigravityGrants(), ", "), AntigravitySettingsPath(), config.Path("backups"))},
		}
	}
	return nil
}

func dirFor(agent string) string {
	switch agent {
	case "claude":
		return plugin.ClaudeDir
	case "codex":
		return plugin.CodexDir
	case "antigravity":
		return plugin.AntigravityDir
	}
	return plugin.HermesDir
}

func run(ctx context.Context, agent string, args ...string) (string, error) {
	exe, err := AgentExe(agent)
	if err != nil {
		return "", err
	}
	cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(cctx, exe, args...)
	sysx.Background(cmd)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err = cmd.Run()
	return strings.TrimSpace(out.String()), err
}

// Install installs the PeerChirp plugin into an agent through the agent's own
// plugin command, then removes the settings-file setup earlier versions
// wrote, if any.
func Install(ctx context.Context, agent, exe string) []Step {
	steps := Plan(agent, exe)
	if len(steps) == 0 {
		return nil
	}
	root := PluginRoot()
	if err := plugin.Write(root, options(exe)); err != nil {
		finish(&steps[0], "", err)
		return steps
	}
	finish(&steps[0], "", nil)
	if agent == "antigravity" {
		err := copyAntigravityPlugin(options(exe))
		finish(&steps[1], "", err)
		if err == nil {
			finish(&steps[2], "", allowAntigravityTools(AntigravitySettingsPath()))
		}
		return steps
	}
	// The earlier setup goes first: the agents' own commands may rewrite
	// the files it lives in (`hermes plugins enable` re-serialises
	// config.yaml and drops the markers that delimit PeerChirp's entries).
	finish(&steps[1], "", removeLegacy(ctx, agent))
	switch agent {
	case "claude":
		// Re-adding replaces a stale entry; reinstalling refreshes the
		// cached copy of the plugin.
		_, _ = run(ctx, "claude", "plugin", "uninstall", plugin.ID, "--scope", "user")
		_, _ = run(ctx, "claude", "plugin", "marketplace", "remove", plugin.Name)
		out, err := run(ctx, "claude", "plugin", "marketplace", "add", root, "--scope", "user")
		finish(&steps[2], out, err)
		if err == nil {
			out, err = run(ctx, "claude", "plugin", "install", plugin.ID, "--scope", "user")
			finish(&steps[3], out, err)
		}
		if err == nil {
			// After `claude plugin install`, which rewrites the same file.
			finish(&steps[4], "", allowClaudeReply(ClaudeSettingsPath()))
		}
	case "codex":
		_, _ = run(ctx, "codex", "plugin", "remove", plugin.ID)
		_, _ = run(ctx, "codex", "plugin", "marketplace", "remove", plugin.Name)
		out, err := run(ctx, "codex", "plugin", "marketplace", "add", root)
		finish(&steps[2], out, err)
		if err == nil {
			out, err = run(ctx, "codex", "plugin", "add", plugin.ID)
			finish(&steps[3], out, err)
		}
	case "hermes":
		err := copyHermesPlugin(options(exe))
		finish(&steps[2], "", err)
		if err == nil {
			out, err := run(ctx, "hermes", "plugins", "enable", plugin.Name)
			finish(&steps[3], out, err)
		}
	}
	return steps
}

// copyHermesPlugin writes the Hermes plugin into Hermes' plugin directory.
func copyHermesPlugin(o plugin.Options) error {
	dir := hermes.PluginDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for path, b := range plugin.Files(o) {
		if !strings.HasPrefix(path, plugin.HermesDir+"/") {
			continue
		}
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(strings.TrimPrefix(path, plugin.HermesDir+"/"))), b, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// removeLegacy removes the MCP server registration and settings-file hooks
// that earlier versions of `peerchirp install` wrote.
func removeLegacy(ctx context.Context, agent string) error {
	switch agent {
	case "claude":
		_, _ = run(ctx, "claude", "mcp", "remove", "--scope", "user", "peerchirp")
		return removeHooks(ClaudeSettingsPath(), "claude")
	case "codex":
		_, _ = run(ctx, "codex", "mcp", "remove", "peerchirp")
		return removeHooks(CodexHooksPath(), "codex")
	case "hermes":
		return removeHermes(HermesConfigPath())
	}
	return nil
}

// Uninstall removes the plugin and any earlier setup.
func Uninstall(ctx context.Context, agent string) []Step {
	if agent == "antigravity" {
		s := []Step{
			{Agent: agent, Action: "remove plugin", Detail: antigravity.PluginDir()},
			{Agent: agent, Action: "remove tool grants", Detail: strings.Join(AntigravityGrants(), ", ") + " in " + AntigravitySettingsPath()},
		}
		finish(&s[0], "", removeAntigravityPlugin())
		finish(&s[1], "", removeAntigravityTools(AntigravitySettingsPath()))
		return s
	}
	s := []Step{{Agent: agent, Action: "remove earlier setup", Detail: "settings-file setup from earlier versions"}, {Agent: agent, Action: "remove plugin"}}
	switch agent {
	case "claude", "codex", "hermes":
		// Before the agents' own commands rewrite the files (see Install).
		finish(&s[0], "", removeLegacy(ctx, agent))
	default:
		return nil
	}
	switch agent {
	case "claude":
		s[1].Detail = "claude plugin uninstall " + plugin.ID + "; claude plugin marketplace remove " + plugin.Name
		_, _ = run(ctx, "claude", "plugin", "uninstall", plugin.ID, "--scope", "user")
		out, err := run(ctx, "claude", "plugin", "marketplace", "remove", plugin.Name)
		if err != nil && !claude.PluginEnabled() {
			err = nil // nothing was installed
		}
		finish(&s[1], out, err)
		rule := Step{Agent: agent, Action: "remove reply rule", Detail: ClaudeReplyRule + " in " + ClaudeSettingsPath()}
		finish(&rule, "", removeClaudeReply(ClaudeSettingsPath()))
		s = append(s, rule)
	case "codex":
		s[1].Detail = "codex plugin remove " + plugin.ID + "; codex plugin marketplace remove " + plugin.Name
		_, _ = run(ctx, "codex", "plugin", "remove", plugin.ID)
		out, err := run(ctx, "codex", "plugin", "marketplace", "remove", plugin.Name)
		if err != nil && !codex.PluginEnabled() {
			err = nil
		}
		finish(&s[1], out, err)
		// After Codex's own commands, which rewrite the file.
		trust := Step{Agent: agent, Action: "remove hook trust", Detail: "PeerChirp's hook entries in " + CodexConfigPath()}
		finish(&trust, "", removeCodexHookTrust(CodexConfigPath()))
		s = append(s, trust)
	case "hermes":
		s[1].Detail = "hermes plugins disable peerchirp; remove " + hermes.PluginDir()
		_, _ = run(ctx, "hermes", "plugins", "disable", plugin.Name)
		finish(&s[1], "", removeHermesPlugin())
	}
	return s
}

// removeHermesPlugin deletes the files install wrote, and the directory
// when nothing else is left in it.
func removeHermesPlugin() error {
	dir := hermes.PluginDir()
	for path := range plugin.Files(plugin.Options{}) {
		if strings.HasPrefix(path, plugin.HermesDir+"/") {
			if err := os.Remove(filepath.Join(dir, filepath.FromSlash(strings.TrimPrefix(path, plugin.HermesDir+"/")))); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	_ = os.RemoveAll(filepath.Join(dir, "__pycache__"))
	_ = os.Remove(dir) // only succeeds when empty
	return nil
}

func finish(s *Step, out string, err error) {
	if err != nil {
		s.Err = strings.TrimSpace(err.Error() + " " + out)
		return
	}
	s.Done = true
}

func backup(path string) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	name := fmt.Sprintf("%s-%s.bak", strings.ReplaceAll(filepath.Base(filepath.Dir(path))+"-"+filepath.Base(path), string(filepath.Separator), "-"), time.Now().UTC().Format("20060102T150405Z"))
	return config.WriteFileAtomic(config.Path("backups", name), b, 0o600)
}

func readJSON(path string) (map[string]any, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return map[string]any{}, nil
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("%s is not valid JSON; leaving it untouched: %w", path, err)
	}
	return m, nil
}

func writeJSON(path string, m map[string]any) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return config.WriteFileAtomic(path, append(b, '\n'), 0o600)
}

func removeHooks(path, provider string) error {
	m, err := readJSON(path)
	if err != nil {
		return err
	}
	if _, ok := m["hooks"]; !ok {
		return nil
	}
	if err := backup(path); err != nil {
		return err
	}
	stripHooks(m, provider)
	return writeJSON(path, m)
}

// stripHooks removes every hook entry whose command is a PeerChirp hook for the
// provider, leaving all other entries in place.
func stripHooks(m map[string]any, provider string) {
	hooks, _ := m["hooks"].(map[string]any)
	if hooks == nil {
		return
	}
	marker := hookMarker(provider)
	for ev, v := range hooks {
		groups, _ := v.([]any)
		var keep []any
		for _, g := range groups {
			gm, _ := g.(map[string]any)
			if gm == nil {
				keep = append(keep, g)
				continue
			}
			inner, _ := gm["hooks"].([]any)
			var innerKeep []any
			for _, h := range inner {
				hm, _ := h.(map[string]any)
				if cmd, _ := hm["command"].(string); hm != nil && strings.Contains(cmd, marker) && strings.Contains(cmd, "peerchirp") {
					continue
				}
				innerKeep = append(innerKeep, h)
			}
			if len(innerKeep) == 0 && len(inner) > 0 {
				continue
			}
			gm["hooks"] = innerKeep
			keep = append(keep, gm)
		}
		if len(keep) == 0 {
			delete(hooks, ev)
		} else {
			hooks[ev] = keep
		}
	}
	if len(hooks) == 0 {
		delete(m, "hooks")
	}
}

// Installed reports whether the PeerChirp plugin is installed in an agent.
func Installed(provider string) bool {
	switch provider {
	case "claude":
		return claude.PluginEnabled()
	case "codex":
		return codex.PluginEnabled()
	case "hermes":
		return hermes.PluginInstalled()
	case "antigravity":
		return antigravityPluginEnabled()
	}
	return false
}

// LegacyInstalled reports whether the settings-file setup earlier versions
// wrote is still present for a provider.
func LegacyInstalled(provider string) bool {
	switch provider {
	case "claude", "codex", "hermes":
	default:
		return false // Antigravity had no earlier setup
	}
	if provider == "hermes" {
		return hermes.MCPConfigured() || HermesHooksInstalled()
	}
	path := ClaudeSettingsPath()
	if provider == "codex" {
		path = CodexHooksPath()
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	return bytes.Contains(b, []byte(hookMarker(provider)))
}
