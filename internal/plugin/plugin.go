// Package plugin generates PeerChirp's native plugins: a Claude Code plugin, a
// Codex plugin, a Hermes Agent plugin and an Antigravity plugin, plus the
// Claude Code and Codex marketplace files that let each agent install them
// with its own plugin command.
//
// The same generator writes the copy checked into the repository (which
// runs `peerchirp` from PATH) and the copy `peerchirp install` writes under the
// PeerChirp home (which runs the installed binary by absolute path).
package plugin

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Rasheek16/peerchirp/internal/guide"
	"github.com/Rasheek16/peerchirp/internal/mcp"
)

// Name is the plugin's name and its marketplace's name in every agent.
const Name = "peerchirp"

// ID is the plugin's id in Claude Code and Codex: plugin@marketplace.
const ID = Name + "@" + Name

// Version is the plugin version; it follows PeerChirp's.
const Version = "0.2.0"

const (
	description = "Talk to other AI agent sessions on this computer: ask Claude Code, Codex, Hermes or Antigravity, hand work off, and get replies back in this session."
	author      = "PeerChirp contributors"
	license     = "Apache-2.0"
)

var keywords = []string{"agents", "multi-agent", "messaging", "claude-code", "codex", "hermes", "antigravity"}

// Events are the Claude Code and Codex hook events the plugins use.
var Events = []string{"SessionStart", "UserPromptSubmit", "PostToolUse", "Stop", "SessionEnd"}

// HermesEvents are the Hermes plugin hooks.
var HermesEvents = []string{"on_session_start", "pre_llm_call", "on_session_end", "on_session_finalize"}

// AntigravityEvents are the Antigravity plugin hooks. PreInvocation runs
// before every model call, so a message reaches a running conversation
// between its steps.
var AntigravityEvents = []string{"SessionStart", "PreInvocation", "Stop"}

// Options say which binary the plugins run and which PeerChirp home they use.
type Options struct {
	// Exe is the peerchirp binary: "peerchirp" to use PATH, or an absolute path.
	Exe string
	// Home is the PeerChirp home to pin, or "" for the default (~/.peerchirp or
	// $PEERCHIRP_HOME in the agent's environment).
	Home string
	// Windows says the plugins run on Windows, which decides how hook
	// commands quote paths (see command).
	Windows bool
}

// Dirs inside a generated tree.
const (
	ClaudeDir      = "plugins/claude"
	CodexDir       = "plugins/codex"
	HermesDir      = "plugins/hermes/peerchirp"
	AntigravityDir = "plugins/antigravity/peerchirp"
)

// Files returns every generated file, keyed by slash-separated path
// relative to the root of the tree.
func Files(o Options) map[string][]byte {
	if o.Exe == "" {
		o.Exe = "peerchirp"
	}
	f := map[string][]byte{}
	put := func(path string, v any) { f[path] = jsonBytes(v) }

	// Claude Code: a marketplace at the root lists the plugin.
	put(".claude-plugin/marketplace.json", map[string]any{
		"$schema":     "https://json.schemastore.org/claude-code-marketplace.json",
		"name":        Name,
		"description": "PeerChirp's Claude Code plugin.",
		"owner":       map[string]any{"name": author},
		"plugins": []any{map[string]any{
			"name": Name, "source": "./" + ClaudeDir, "description": description,
			"version": Version, "license": license, "keywords": keywords, "category": "productivity",
		}},
	})
	put(ClaudeDir+"/.claude-plugin/plugin.json", map[string]any{
		"$schema":     "https://json.schemastore.org/claude-code-plugin-manifest.json",
		"name":        Name,
		"version":     Version,
		"description": description,
		"author":      map[string]any{"name": author},
		"license":     license,
		"keywords":    keywords,
	})
	put(ClaudeDir+"/.mcp.json", map[string]any{"mcpServers": map[string]any{Name: server(o, false)}})
	put(ClaudeDir+"/hooks/hooks.json", map[string]any{"hooks": hooks(o, "claude")})
	f[ClaudeDir+"/skills/peerchirp/SKILL.md"] = skill()

	// Codex: the same shape under .codex-plugin, with the marketplace file
	// where Codex looks for it.
	put(".agents/plugins/marketplace.json", map[string]any{
		"name":      Name,
		"interface": map[string]any{"displayName": "PeerChirp"},
		"plugins": []any{map[string]any{
			"name":     Name,
			"source":   map[string]any{"source": "local", "path": "./" + CodexDir},
			"policy":   map[string]any{"installation": "AVAILABLE", "authentication": "ON_INSTALL"},
			"category": "Developer Tools",
		}},
	})
	put(CodexDir+"/.codex-plugin/plugin.json", map[string]any{
		"name":        Name,
		"version":     Version,
		"description": description,
		"author":      map[string]any{"name": author},
		"license":     license,
		"keywords":    keywords,
		"skills":      "./skills/",
		"mcpServers":  "./.mcp.json",
		"hooks":       map[string]any{"hooks": hooks(o, "codex")},
		"interface": map[string]any{
			"displayName":      "PeerChirp",
			"shortDescription": "Talk to other agent sessions",
			"longDescription":  "PeerChirp lets Codex ask Claude Code, Hermes, Antigravity and your other Codex sessions questions, hand work off, and get the replies back here. Messages to sessions that are closed resume them; replies arrive in this conversation on their own.",
			"developerName":    author,
			"category":         "Developer Tools",
			"capabilities":     []string{"Interactive", "Read", "Write"},
			"defaultPrompt": []string{
				"Ask Claude Code for a second opinion on this change",
				"Hand these failing tests to a new Claude Code session",
				"Check what my other Codex session is working on",
			},
		},
	})
	put(CodexDir+"/.mcp.json", map[string]any{"mcpServers": map[string]any{Name: server(o, true)}})
	f[CodexDir+"/skills/peerchirp/SKILL.md"] = skill()

	// Hermes Agent: a directory plugin with native tools and in-process
	// hooks (no MCP server and no shell hooks).
	f[HermesDir+"/plugin.yaml"] = hermesManifest()
	f[HermesDir+"/__init__.py"] = hermesInit(o)
	f[HermesDir+"/tools.json"] = jsonBytes(hermesTools())

	// Antigravity: a plugin folder with the MCP server, shell hooks, a rule
	// that says when to use PeerChirp, and the skill.
	put(AntigravityDir+"/plugin.json", map[string]any{
		"name":        Name,
		"displayName": "PeerChirp",
		"description": description,
		"author":      map[string]any{"name": author},
	})
	put(AntigravityDir+"/mcp_config.json", map[string]any{"mcpServers": map[string]any{Name: server(o, false)}})
	put(AntigravityDir+"/hooks.json", map[string]any{Name: antigravityHooks(o)})
	f[AntigravityDir+"/rules/AGENTS.md"] = antigravityRules()
	f[AntigravityDir+"/skills/peerchirp/SKILL.md"] = skill()
	return f
}

// AntigravityServer is the name Antigravity gives the plugin's MCP server:
// the plugin's folder name and the server's, joined.
const AntigravityServer = Name + "_" + Name

// antigravityHooks are the plugin's hooks.json entries. Antigravity runs
// them with cmd /c on Windows and sh -c elsewhere, in the plugin's folder.
func antigravityHooks(o Options) map[string]any {
	h := map[string]any{}
	for _, ev := range AntigravityEvents {
		h[ev] = []any{map[string]any{"type": "command", "command": command(o, false, "hook", "antigravity", ev), "timeout": 15}}
	}
	return h
}

// antigravityRules is the rule the plugin adds to every conversation: the
// note other agents get from their session-start hook.
func antigravityRules() []byte {
	return []byte("# PeerChirp\n\n" + guide.SessionStart + "\n\nPeerChirp's tools (send_message, reply, list_sessions and the others) are on the MCP server " + AntigravityServer + ", which Antigravity loads on demand: call one with call_mcp_tool, ServerName \"" + AntigravityServer + "\" and ToolName the tool's name (for example \"reply\"). Each tool's parameters are in ~/.gemini/antigravity/mcp/" + AntigravityServer + "/<tool>.json.\n")
}

// Write writes the generated tree under root, replacing generated files
// and leaving anything else alone.
func Write(root string, o Options) error {
	files := Files(o)
	for _, p := range sortedKeys(files) {
		dst := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, files[p], 0o644); err != nil {
			return err
		}
	}
	return nil
}

func sortedKeys(m map[string][]byte) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func jsonBytes(v any) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
	return b.Bytes()
}

// command is the shell command a hook runs. Paths use forward slashes,
// which every agent's shell accepts, and stay unquoted when they can: a
// plain word means the same thing to bash, sh, cmd and PowerShell. Paths
// that need quoting are quoted for the shell the agent runs hooks with:
// Codex on Windows runs them with PowerShell, where a quoted program must
// follow the call operator and single quotes keep `$` literal; Claude Code
// and Codex elsewhere use a POSIX shell (Git Bash for Claude on Windows).
func command(o Options, powershell bool, args ...string) string {
	q := func(s string) string { return shellQuote(o.path(s), powershell) }
	prog := q(o.Exe)
	if powershell && prog != o.path(o.Exe) {
		prog = "& " + prog
	}
	parts := []string{prog}
	if o.Home != "" {
		parts = append(parts, "--home", q(o.Home))
	}
	return strings.Join(append(parts, args...), " ")
}

// path writes a path for the plugin files: forward slashes for Windows
// paths, whatever system generates the files, so the output depends only on
// the options.
func (o Options) path(s string) string {
	if o.Windows {
		return strings.ReplaceAll(s, `\`, "/")
	}
	return s
}

func shellQuote(s string, powershell bool) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_./:-") == "" {
		return s
	}
	if powershell {
		return "'" + strings.ReplaceAll(s, "'", "''") + "'"
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "$", `\$`, "`", "\\`").Replace(s) + `"`
}

// server is the plugin's tool server entry. Codex passes MCP servers only
// the variables it is told to, so its entry lists the ones PeerChirp reads.
func server(o Options, codex bool) map[string]any {
	s := map[string]any{"command": o.path(o.Exe), "args": []string{"mcp"}}
	if o.Home != "" {
		s["env"] = map[string]string{"PEERCHIRP_HOME": o.path(o.Home)}
	}
	if codex {
		vars := []string{"PEERCHIRP_LAUNCH_TOKEN"}
		if o.Home == "" {
			vars = append([]string{"PEERCHIRP_HOME"}, vars...)
		}
		s["env_vars"] = vars
		// Answering a message and reading PeerChirp's own state need no
		// approval; Codex's automatic review otherwise refuses replies to
		// other agent sessions. Sending and cancelling keep the session's
		// normal approval.
		tools := map[string]any{}
		for _, t := range mcp.PreApproved() {
			tools[t] = map[string]string{"approval_mode": "approve"}
		}
		s["tools"] = tools
	}
	return s
}

func hooks(o Options, provider string) map[string]any {
	powershell := provider == "codex" && o.Windows
	h := map[string]any{}
	for _, ev := range Events {
		// SessionEnd only reports state; Codex caps its timeout at 3s.
		timeout := 15
		if ev == "SessionEnd" {
			timeout = 3
		}
		list := []any{map[string]any{
			"type": "command", "command": command(o, powershell, "hook", provider, ev), "timeout": timeout,
		}}
		if provider == "claude" && (ev == "Stop" || ev == "SessionStart") {
			// In the background (asyncRewake), wait for a message to this
			// open session and wake it when one arrives, so an answer
			// never waits for the person to type.
			list = append(list, map[string]any{
				"type": "command", "command": command(o, powershell, "hook", provider, WaitEvent),
				"asyncRewake": true, "timeout": WaitSeconds,
			})
		}
		h[ev] = []any{map[string]any{"matcher": "", "hooks": list}}
	}
	return h
}

// WaitEvent and WaitSeconds describe the background wait hook (see
// hooks.Wait); they are repeated here so the generator does not depend on
// the hook runtime.
const (
	WaitEvent   = "Wait"
	WaitSeconds = 8 * 60 * 60
)

func skill() []byte {
	return []byte(fmt.Sprintf("---\nname: peerchirp\ndescription: %s\n---\n\n%s", yamlString(guide.SkillDescription), guide.Skill))
}

func yamlString(s string) string {
	b, _ := json.Marshal(s) // a JSON string is a valid YAML double-quoted scalar
	return string(b)
}

func hermesManifest() []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "name: %s\nversion: %s\ndescription: %s\nauthor: %s\n", Name, Version, yamlString(description), yamlString(author))
	b.WriteString("provides_tools:\n")
	for _, t := range hermesTools() {
		fmt.Fprintf(&b, "  - %s\n", t.Name)
	}
	b.WriteString("hooks:\n")
	for _, ev := range HermesEvents {
		fmt.Fprintf(&b, "  - %s\n", ev)
	}
	return []byte(b.String())
}

// HermesPrefix starts every PeerChirp tool name in Hermes. Hermes has its own
// send_message tool, and plugin tools share one namespace.
const HermesPrefix = "peerchirp_"

type hermesTool struct {
	Name        string         `json:"name"`
	Tool        string         `json:"tool"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
	Timeout     int            `json:"timeout"`
}

func hermesTools() []hermesTool {
	var out []hermesTool
	for _, t := range mcp.Tools() {
		desc := t.Description
		switch t.Name {
		case "send_message":
			desc += " " + guide.WhenFor(HermesPrefix)
		case "reply":
			desc += " " + guide.RulesFor(HermesPrefix)
		}
		timeout := 150
		if t.Name == "wait_for_messages" {
			timeout = 690
		}
		out = append(out, hermesTool{Name: HermesPrefix + t.Name, Tool: t.Name, Description: desc, Parameters: t.InputSchema, Timeout: timeout})
	}
	return out
}

func hermesInit(o Options) []byte {
	exe, _ := json.Marshal(o.path(o.Exe))
	home, _ := json.Marshal(o.path(o.Home))
	return []byte(strings.NewReplacer("{{EXE}}", string(exe), "{{HOME}}", string(home)).Replace(hermesInitTemplate))
}

const hermesInitTemplate = `"""PeerChirp for Hermes Agent.

Gives Hermes native tools to talk to other AI agent sessions on this
computer (Claude Code, Codex, other Hermes sessions) and the hooks that
register this session and deliver incoming messages. Generated by
` + "`peerchirp install hermes`" + `; edits are overwritten on the next install.
"""

from __future__ import annotations

import json
import os
import subprocess
import sys
import threading
import time
from pathlib import Path

PEERCHIRP = {{EXE}}
PEERCHIRP_HOME = {{HOME}}
_HERE = Path(__file__).resolve().parent
_NO_WINDOW = getattr(subprocess, "CREATE_NO_WINDOW", 0) if sys.platform == "win32" else 0
_CTX = None
_WAKE = {"sid": "", "thread": None}
_WAKE_LOCK = threading.Lock()


def _session_id() -> str:
    try:
        from gateway.session_context import get_session_env

        return get_session_env("HERMES_SESSION_ID", "") or ""
    except Exception:
        return os.environ.get("HERMES_SESSION_ID", "")


def _run(argv, payload, timeout, session_id=""):
    env = dict(os.environ)
    if PEERCHIRP_HOME:
        env["PEERCHIRP_HOME"] = PEERCHIRP_HOME
    # PeerChirp trusts this only when the process that runs it is Hermes.
    sid = session_id or _session_id()
    if sid:
        env["PEERCHIRP_HERMES_SESSION"] = sid
    return subprocess.run(
        [PEERCHIRP, *argv],
        input=json.dumps(payload),
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
        timeout=timeout,
        env=env,
        creationflags=_NO_WINDOW,
    )


def _error(code, message):
    return json.dumps({"error": {"code": code, "message": message}})


def _tool(name, timeout):
    def handler(args, **kwargs):
        # Hermes passes the calling agent's session id. Prefer it to
        # HERMES_SESSION_ID: that variable is process-wide, and Hermes'
        # background review overwrites it with a throwaway id it never saves,
        # which made every later tool call fail with session_not_found.
        sid = kwargs.get("session_id") or ""
        try:
            p = _run(["tool", name], args or {}, timeout, sid)
        except subprocess.TimeoutExpired:
            return _error("timeout", "PeerChirp did not answer in time")
        except OSError as exc:
            return _error("peerchirp_unavailable", f"could not run peerchirp: {exc}")
        out = (p.stdout or "").strip()
        if out:
            return out
        return _error("peerchirp_failed", (p.stderr or "").strip()[-2000:] or f"peerchirp exited with {p.returncode}")

    return handler


def _cli():
    # Hermes' inject_message reaches only an interactive window: it keeps a
    # reference to that window, and none in one-shot "hermes chat -q" runs
    # (how PeerChirp resumes sessions) or in gateway mode. The same reference
    # tells whether the window is idle, so a message never cuts into a turn.
    manager = getattr(_CTX, "_manager", None)
    return getattr(manager, "_cli_ref", None)


def _idle(cli):
    if getattr(cli, "_agent_running", True):
        return False
    pending = getattr(cli, "_pending_input", None)
    return pending is not None and pending.empty()


def _hand_over(cli, text):
    try:
        if _idle(cli):
            return bool(_CTX.inject_message(text))
        # A turn began meanwhile: queue the message as the next input instead
        # of interrupting the person's turn, as inject_message would.
        cli._pending_input.put(text)
        return True
    except Exception:
        return False


def _wake_loop():
    # While the window is idle, wait for a PeerChirp message for this session
    # and start a turn with it, so an answer shows up without the person
    # typing first. During a turn, pre_llm_call delivers instead.
    pause = 1.0
    while True:
        cli = _cli()
        sid = _WAKE["sid"]
        if cli is None or not sid or not _idle(cli):
            time.sleep(1.0)
            continue
        started = time.monotonic()
        out = None
        try:
            p = _run(["hook", "hermes", "Wait"], {"hook_event_name": "Wait", "session_id": sid, "cwd": os.getcwd()}, None, sid)
            out = json.loads((p.stdout or "").strip() or "null")
        except Exception:
            pass
        text = out.get("inject") if isinstance(out, dict) else None
        if text:
            _hand_over(cli, text)
            pause = 1.0
            continue
        # Nothing to hand over: a turn started, the session ended, or PeerChirp
        # cannot wait here. When that comes back at once, wait longer each
        # time, so a setup where waiting cannot work does not spin.
        if time.monotonic() - started < 5:
            time.sleep(pause)
            pause = min(pause * 2, 60.0)
        else:
            pause = 1.0


def _track(event, sid):
    if event == "on_session_start":
        with _WAKE_LOCK:
            _WAKE["sid"] = sid
            if _WAKE["thread"] is None and _cli() is not None and hasattr(_CTX, "inject_message"):
                _WAKE["thread"] = threading.Thread(target=_wake_loop, name="peerchirp-wake", daemon=True)
                _WAKE["thread"].start()
    elif event == "on_session_finalize" and _WAKE["sid"] == sid:
        # on_session_end fires after every turn; finalize is the real end.
        _WAKE["sid"] = ""


def _hook(event):
    def callback(**kwargs):
        sid = kwargs.get("session_id") or ""
        if not sid:
            return None
        payload = {"hook_event_name": event, "session_id": sid, "cwd": os.getcwd()}
        try:
            p = _run(["hook", "hermes", event], payload, 15, sid)
            out = json.loads(p.stdout or "null")
        except Exception:
            out = None
        try:
            _track(event, sid)
        except Exception:
            pass
        if event == "pre_llm_call" and isinstance(out, dict) and out.get("context"):
            return {"context": out["context"]}
        return None

    return callback


def register(ctx):
    global _CTX
    _CTX = ctx
    tools = json.loads((_HERE / "tools.json").read_text(encoding="utf-8"))
    for t in tools:
        ctx.register_tool(
            name=t["name"],
            toolset="peerchirp",
            schema={"name": t["name"], "description": t["description"], "parameters": t["parameters"]},
            handler=_tool(t["tool"], t["timeout"]),
            description=t["description"],
        )
    for event in ("on_session_start", "pre_llm_call", "on_session_end", "on_session_finalize"):
        ctx.register_hook(event, _hook(event))
`

// Digest identifies the generated plugin: it changes whenever any file
// would, such as after a PeerChirp update or when the binary moves.
func Digest(o Options) string {
	files := Files(o)
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	h := sha256.New()
	for _, n := range names {
		fmt.Fprintf(h, "%s\x00%d\x00", n, len(files[n]))
		h.Write(files[n])
	}
	return hex.EncodeToString(h.Sum(nil))
}
