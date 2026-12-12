package install

// Keeping the setup current, so nobody runs setup twice.
//
// Setup records, for each agent, the agent program it found and the plugin
// it installed. Ensure compares that record with the computer; the daemon
// runs it when it starts and every few minutes:
//
//   - an agent installed after PeerChirp (a CLI, an editor extension or a
//     desktop app) is set up as soon as it appears;
//   - after PeerChirp is updated or moved, every plugin is refreshed;
//   - after an agent update that dropped the plugin or its files, the
//     plugin is installed again; after any Codex update, Codex's trust in
//     PeerChirp's hooks is checked again;
//   - a plugin the person removed or turned off in the agent itself, with
//     no agent update in between, is left alone, and so is an agent removed
//     with `peerchirp uninstall`. `peerchirp setup` sets them up again.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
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

// Agents lists the agents PeerChirp installs into, in display order.
var Agents = []string{"claude", "codex", "hermes", "antigravity"}

// AgentExe finds an agent's program wherever it is installed.
func AgentExe(agent string) (string, error) {
	switch agent {
	case "claude":
		return claude.Executable()
	case "codex":
		return codex.Executable()
	case "hermes":
		return hermes.Executable()
	case "antigravity":
		return antigravity.AnyExecutable()
	}
	return "", fmt.Errorf("unknown agent %q", agent)
}

// filesPresent reports whether the agent's copy of the plugin is on disk.
func filesPresent(agent string) bool {
	switch agent {
	case "claude":
		return claude.PluginFilesPresent()
	case "codex":
		return codex.PluginFilesPresent()
	}
	return Installed(agent)
}

// What Ensure uses, replaced in tests.
var (
	findAgent    = AgentExe
	isInstalled  = Installed
	isOnDisk     = filesPresent
	installAgent = Install
	trustHooks   = codex.TrustPluginHooks
	codexTrust   = codexTrustState
)

// retryAfter is how long Ensure waits before trying a failed agent again.
const retryAfter = time.Hour

type agentRecord struct {
	Exe     string `json:"exe"`
	Stamp   string `json:"stamp"`
	Plugin  string `json:"plugin"`
	Removed bool   `json:"removed,omitempty"`
	// RemovedIn says where: "agent" (in the agent itself) or "peerchirp"
	// (`peerchirp uninstall`).
	RemovedIn string    `json:"removed_in,omitempty"`
	Failed    string    `json:"failed,omitempty"`
	At        time.Time `json:"at"`
	// TrustStamp is Codex's config.toml as it was after PeerChirp last
	// trusted its hooks there (see codexTrustState).
	TrustStamp string `json:"trust_stamp,omitempty"`
}

type record struct {
	Agents map[string]agentRecord `json:"agents"`
}

func recordPath() string { return config.Path("setup.json") }

func loadRecord() record {
	r := record{Agents: map[string]agentRecord{}}
	if b, err := os.ReadFile(recordPath()); err == nil {
		_ = json.Unmarshal(b, &r)
	}
	if r.Agents == nil {
		r.Agents = map[string]agentRecord{}
	}
	return r
}

func saveRecord(r record) error {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return config.WriteFileAtomic(recordPath(), append(b, '\n'), 0o600)
}

// stamp changes when the agent program is updated, replaced or moved.
func stamp(path string) string {
	st, err := os.Stat(path)
	if err != nil {
		return path
	}
	return fmt.Sprintf("%s|%d|%d", path, st.Size(), st.ModTime().UnixNano())
}

// Outcome is what Ensure did for one agent.
type Outcome struct {
	Agent string `json:"agent"`
	Exe   string `json:"exe,omitempty"`
	// Action is one of: not found, installed, refreshed, repaired, checked,
	// unchanged, left alone, failed.
	Action  string `json:"action"`
	Why     string `json:"why,omitempty"`
	Trusted int    `json:"trusted_hooks,omitempty"`
	Err     string `json:"error,omitempty"`
	// Steps are the changes made when the plugin was installed.
	Steps []Step `json:"steps,omitempty"`
}

// Changed reports whether Ensure changed something or failed for the agent.
func (o Outcome) Changed() bool {
	switch o.Action {
	case "installed", "refreshed", "repaired", "failed":
		return true
	}
	return o.Trusted > 0
}

// ErrBusy means another PeerChirp process is changing the setup.
var ErrBusy = errors.New("another PeerChirp process is updating the agents' setup")

// Ensure brings every agent's setup up to date, as described at the top of
// this file. With force, as `peerchirp setup` runs it, every agent found is
// set up again, including one removed earlier, and Ensure waits for another
// PeerChirp process that is updating the setup instead of returning ErrBusy.
func Ensure(ctx context.Context, exe string, force bool) ([]Outcome, error) {
	return EnsureAgents(ctx, exe, force, Agents)
}

// EnsureAgents is Ensure for some of the agents.
func EnsureAgents(ctx context.Context, exe string, force bool, agents []string) ([]Outcome, error) {
	unlock, err := lockSetup(ctx, force)
	if err != nil {
		return nil, err
	}
	defer unlock()
	rec := loadRecord()
	digest := plugin.Digest(options(exe))
	now := time.Now().UTC()
	var out []Outcome
	dirty := false
	for _, a := range agents {
		o := Outcome{Agent: a}
		ax, err := findAgent(a)
		if err != nil {
			o.Action = "not found"
			out = append(out, o)
			continue
		}
		o.Exe = ax
		st := stamp(ax)
		prev, had := rec.Agents[a]
		updated := had && prev.Stamp != st
		on := isInstalled(a)
		whole := on && isOnDisk(a)
		install, trust := false, false
		switch {
		case force:
			install, o.Action, o.Why = true, "installed", "setup"
		case prev.Removed:
			o.Action, o.Why = "left alone", removedWhy(prev.RemovedIn)
		case !had:
			install, o.Action, o.Why = true, "installed", "found an agent that was not set up yet"
		case prev.Failed != "" && now.Sub(prev.At) < retryAfter:
			o.Action, o.Why = "unchanged", "the last attempt failed; trying again later"
		case prev.Failed != "":
			install, o.Action, o.Why = true, "repaired", "trying again after: "+prev.Failed
		case prev.Plugin != digest && on:
			install, o.Action, o.Why = true, "refreshed", "PeerChirp was updated or moved"
		case updated && !whole:
			install, o.Action, o.Why = true, "repaired", "the agent was updated and its PeerChirp plugin was missing or incomplete"
		case on && !whole:
			install, o.Action, o.Why = true, "repaired", "the plugin's files were missing"
		case !on:
			// Gone or turned off with no agent update in between: the
			// person did it in the agent. Later updates must not undo it.
			o.Action, o.Why = "left alone", removedWhy("agent")
			if !prev.Removed {
				prev.Removed, prev.RemovedIn, prev.At = true, "agent", now
				rec.Agents[a], dirty = prev, true
			}
		case updated:
			trust, o.Action, o.Why = a == "codex", "checked", "the agent was updated"
		case a == "codex" && codexTrustGone(prev.TrustStamp):
			trust, o.Action, o.Why = true, "checked", "PeerChirp's hooks were no longer trusted in Codex"
		default:
			o.Action = "unchanged"
		}
		if install {
			var errs []string
			o.Steps = installAgent(ctx, a, exe)
			for _, s := range o.Steps {
				if !s.Done && s.Err != "" {
					errs = append(errs, s.Action+": "+s.Err)
				}
			}
			if len(errs) > 0 {
				o.Action, o.Err = "failed", strings.Join(errs, "; ")
			} else {
				trust = a == "codex"
			}
		}
		if trust {
			n, err := trustHooks(ctx, exe)
			o.Trusted = n
			if err != nil {
				o.Action, o.Err = "failed", "trusting PeerChirp's hooks in Codex: "+err.Error()
			}
		}
		switch o.Action {
		case "installed", "refreshed", "repaired", "checked", "failed":
			r := agentRecord{Exe: ax, Stamp: st, Plugin: digest, At: now}
			if a == "codex" {
				_, r.TrustStamp = codexTrust()
			}
			if o.Action == "failed" {
				r.Failed = o.Err
			}
			rec.Agents[a], dirty = r, true
		}
		out = append(out, o)
	}
	if dirty {
		if err := saveRecord(rec); err != nil {
			return out, err
		}
	}
	return out, nil
}

// MarkRemoved records that the person removed PeerChirp from an agent, so
// Ensure leaves that agent alone until `peerchirp setup` runs again.
func MarkRemoved(agent string) error {
	unlock, err := lockSetup(context.Background(), true)
	if err != nil {
		return err
	}
	defer unlock()
	rec := loadRecord()
	r := rec.Agents[agent]
	r.Removed, r.RemovedIn, r.At = true, "peerchirp", time.Now().UTC()
	rec.Agents[agent] = r
	return saveRecord(rec)
}

// lockSetup keeps two PeerChirp processes (the daemon and `peerchirp setup`)
// from changing the agents' setup at once.
func lockSetup(ctx context.Context, wait bool) (func(), error) {
	path := config.Path("setup.lock")
	if err := os.MkdirAll(config.Home(), 0o700); err != nil {
		return nil, err
	}
	deadline := time.Now().Add(5 * time.Minute)
	for {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			fmt.Fprint(f, os.Getpid())
			f.Close()
			return func() { os.Remove(path) }, nil
		}
		if stale(path) {
			os.Remove(path)
			continue
		}
		if !wait || time.Now().After(deadline) {
			return nil, ErrBusy
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// stale reports whether a lock's holder has exited or held it too long.
func stale(path string) bool {
	st, err := os.Stat(path)
	if err != nil {
		return false
	}
	if time.Since(st.ModTime()) > 15*time.Minute {
		return true
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	return err == nil && pid > 0 && !sysx.Alive(pid)
}

// Origin says in plain words where an agent program was found: on the
// command line, in an editor extension or in a desktop app.
func Origin(exe string) string {
	// Both separators: the path may come from another system (a WSL or
	// remote check reading a Windows path) and this only names the place.
	p := strings.ToLower(strings.ReplaceAll(filepath.ToSlash(exe), `\`, "/"))
	editors := []struct{ dir, name string }{
		{"/.vscode-insiders/", "VS Code Insiders"}, {"/.vscode-server", "VS Code (remote)"}, {"/.vscode/", "VS Code"},
		{"/.vscode-oss/", "VSCodium"}, {"/.cursor", "Cursor"}, {"/.windsurf", "Windsurf"}, {"/.antigravity/", "Antigravity"},
		{"/.kiro/", "Kiro"}, {"/.trae/", "Trae"}, {"/.positron/", "Positron"}, {"/.void/", "Void"},
	}
	if strings.Contains(p, "/extensions/") {
		for _, e := range editors {
			if strings.Contains(p, e.dir) {
				return e.name + " extension"
			}
		}
		return "editor extension"
	}
	switch {
	case strings.Contains(p, "/windowsapps/openai.codex_"), strings.Contains(p, "/codex.app/"):
		return "Codex app"
	case strings.Contains(p, "/claude/claude-code/"):
		return "Claude desktop app"
	case strings.HasSuffix(p, "/antigravity.exe"), strings.Contains(p, "/antigravity.app/"):
		return "Antigravity app"
	}
	return "command line"
}

func removedWhy(where string) string {
	if where == "peerchirp" {
		return "removed with `peerchirp uninstall`; run `peerchirp setup` to add it again"
	}
	return "the plugin was removed or turned off in the agent; run `peerchirp setup` to add it again"
}

// codexTrustGone reports whether Codex's config.toml lost the trust records
// of PeerChirp's hooks since PeerChirp last trusted them. Something other than
// PeerChirp can rewrite that file (Codex's own apps do); without the records,
// Codex does not run the hooks, and a window looks closed to PeerChirp. The
// check only reads the file; trusting again runs when the file changed since
// the last attempt, so a hook Codex will not list is not retried in a loop.
func codexTrustGone(last string) bool {
	missing, st := codexTrust()
	return missing && st != last
}

// codexTrustState reads Codex's config.toml: whether a trust record is
// missing for any of PeerChirp's hooks, and the file's stamp.
func codexTrustState() (missing bool, fileStamp string) {
	p := CodexConfigPath()
	b, err := os.ReadFile(p)
	if err != nil {
		return false, ""
	}
	_, n := withoutHookTrust(string(b), codex.PluginID)
	return n < len(plugin.Events), stamp(p)
}
