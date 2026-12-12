package plugin

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestFilesAreValid(t *testing.T) {
	for _, o := range []Options{{Exe: "peerchirp"}, {Exe: `C:\Program Files\PeerChirp\peerchirp.exe`, Home: `D:\state\peerchirp`, Windows: true}} {
		files := Files(o)
		for path, b := range files {
			if strings.HasSuffix(path, ".json") {
				var v any
				if err := json.Unmarshal(b, &v); err != nil {
					t.Fatalf("%s is not valid JSON: %v", path, err)
				}
			}
		}
		for _, want := range []string{
			".claude-plugin/marketplace.json", ".agents/plugins/marketplace.json",
			ClaudeDir + "/.claude-plugin/plugin.json", ClaudeDir + "/.mcp.json", ClaudeDir + "/hooks/hooks.json", ClaudeDir + "/skills/peerchirp/SKILL.md",
			CodexDir + "/.codex-plugin/plugin.json", CodexDir + "/.mcp.json", CodexDir + "/skills/peerchirp/SKILL.md",
			HermesDir + "/plugin.yaml", HermesDir + "/__init__.py", HermesDir + "/tools.json",
		} {
			if files[want] == nil {
				t.Fatalf("missing %s", want)
			}
		}
		skill := string(files[ClaudeDir+"/skills/peerchirp/SKILL.md"])
		if !strings.HasPrefix(skill, "---\nname: peerchirp\ndescription: \"") || !strings.Contains(skill, "\n---\n\n# PeerChirp") {
			t.Fatalf("skill front matter wrong:\n%.200s", skill)
		}
		hooks := string(files[ClaudeDir+"/hooks/hooks.json"])
		if !strings.Contains(hooks, " hook claude SessionStart") || strings.Contains(hooks, "hook codex") {
			t.Fatalf("claude hooks wrong:\n%s", hooks)
		}
		codex := string(files[CodexDir+"/.codex-plugin/plugin.json"])
		if !strings.Contains(codex, " hook codex Stop") || !strings.Contains(codex, `"mcpServers": "./.mcp.json"`) {
			t.Fatalf("codex manifest wrong:\n%s", codex)
		}
		if o.Home != "" {
			if !strings.Contains(hooks, `--home D:/state/peerchirp hook claude`) {
				t.Fatalf("pinned home missing from hooks:\n%s", hooks)
			}
			if !strings.Contains(string(files[ClaudeDir+"/.mcp.json"]), `"PEERCHIRP_HOME": "D:/state/peerchirp"`) {
				t.Fatal("pinned home missing from the tool server")
			}
			if !strings.Contains(string(files[HermesDir+"/__init__.py"]), `PEERCHIRP_HOME = "D:/state/peerchirp"`) {
				t.Fatal("pinned home missing from the Hermes plugin")
			}
		}
		// Codex passes MCP servers only listed variables; the launch
		// token must be one of them.
		var cm struct {
			MCPServers map[string]struct {
				EnvVars []string `json:"env_vars"`
			} `json:"mcpServers"`
		}
		_ = json.Unmarshal(files[CodexDir+"/.mcp.json"], &cm)
		if !contains(cm.MCPServers["peerchirp"].EnvVars, "PEERCHIRP_LAUNCH_TOKEN") {
			t.Fatalf("codex tool server does not receive the launch token: %+v", cm)
		}
	}
}

// Hook commands must parse in the shell each agent runs them with: a POSIX
// shell for Claude Code (Git Bash on Windows) and for Codex outside Windows,
// PowerShell for Codex on Windows.
func TestHookCommandQuoting(t *testing.T) {
	plain := Options{Exe: "D:/tools/peerchirp.exe", Home: `D:\state\peerchirp`, Windows: true}
	if got := command(plain, true, "hook", "codex", "Stop"); got != "D:/tools/peerchirp.exe --home D:/state/peerchirp hook codex Stop" {
		t.Fatalf("plain paths should stay unquoted: %s", got)
	}
	spaced := Options{Exe: `C:\Users\Jo Smith\bin\peerchirp.exe`, Home: `C:\Users\Jo Smith\.peerchirp`, Windows: true}
	if got := command(spaced, true, "hook", "codex", "Stop"); got != `& 'C:/Users/Jo Smith/bin/peerchirp.exe' --home 'C:/Users/Jo Smith/.peerchirp' hook codex Stop` {
		t.Fatalf("PowerShell quoting wrong: %s", got)
	}
	if got := command(spaced, false, "hook", "claude", "Stop"); got != `"C:/Users/Jo Smith/bin/peerchirp.exe" --home "C:/Users/Jo Smith/.peerchirp" hook claude Stop` {
		t.Fatalf("POSIX quoting wrong: %s", got)
	}
	if got := shellQuote("/opt/it's $HOME", true); got != `'/opt/it''s $HOME'` {
		t.Fatalf("PowerShell must keep $ literal and double single quotes: %s", got)
	}
	if got := shellQuote("/opt/a $b`c", false); got != "\"/opt/a \\$b\\`c\"" {
		t.Fatalf("POSIX must escape $ and backquote: %s", got)
	}
	files := Files(spaced)
	if !strings.Contains(string(files[CodexDir+"/.codex-plugin/plugin.json"]), `& 'C:/Users/Jo Smith/bin/peerchirp.exe'`) {
		t.Fatal("Codex hooks on Windows must use PowerShell quoting")
	}
	if !strings.Contains(string(files[ClaudeDir+"/hooks/hooks.json"]), `\"C:/Users/Jo Smith/bin/peerchirp.exe\"`) {
		t.Fatal("Claude hooks must use POSIX quoting")
	}
}

func TestHermesTools(t *testing.T) {
	var tools []hermesTool
	if err := json.Unmarshal(Files(Options{})[HermesDir+"/tools.json"], &tools); err != nil {
		t.Fatal(err)
	}
	manifest := string(Files(Options{})[HermesDir+"/plugin.yaml"])
	seen := map[string]bool{}
	for _, tl := range tools {
		if !strings.HasPrefix(tl.Name, HermesPrefix) || tl.Name != HermesPrefix+tl.Tool || seen[tl.Name] {
			t.Fatalf("bad tool name %q for %q", tl.Name, tl.Tool)
		}
		seen[tl.Name] = true
		if tl.Parameters["type"] != "object" || tl.Timeout <= 0 {
			t.Fatalf("bad schema for %s", tl.Name)
		}
		if !strings.Contains(manifest, "  - "+tl.Name+"\n") {
			t.Fatalf("%s missing from plugin.yaml provides_tools", tl.Name)
		}
		if tl.Tool == "send_message" && (!strings.Contains(tl.Description, "peerchirp_list_sessions") || !strings.Contains(tl.Description, "Do not wait for the answer")) {
			t.Fatal("send_message description must carry the when-to-use guidance with Hermes tool names")
		}
	}
	if !seen["peerchirp_send_message"] || !seen["peerchirp_reply"] {
		t.Fatal("core tools missing")
	}
}

// TestHermesToolUsesCallerSession runs the generated Hermes plugin: a tool
// call must name the session Hermes passes the handler, not HERMES_SESSION_ID,
// which Hermes' background review leaves set to an id it never saves.
func TestHermesToolUsesCallerSession(t *testing.T) {
	python := ""
	for _, name := range []string{"python3", "python"} {
		if p, err := exec.LookPath(name); err == nil && exec.Command(p, "-c", "pass").Run() == nil {
			python = p
			break
		}
	}
	if python == "" {
		t.Skip("python not available")
	}
	pluginFile := filepath.Join(t.TempDir(), "peerchirp_plugin.py")
	if err := os.WriteFile(pluginFile, Files(Options{})[HermesDir+"/__init__.py"], 0o644); err != nil {
		t.Fatal(err)
	}
	script := `
import importlib.util, os, sys
spec = importlib.util.spec_from_file_location("peerchirp_plugin", sys.argv[1])
m = importlib.util.module_from_spec(spec)
spec.loader.exec_module(m)
seen = []
class Done:
    stdout, stderr, returncode = "{}", "", 0
def run(argv, **kw):
    seen.append(kw["env"].get("PEERCHIRP_HERMES_SESSION", ""))
    return Done()
m.subprocess.run = run
os.environ["HERMES_SESSION_ID"] = "phantom"
m._tool("reply", 5)({}, session_id="real")
m._tool("reply", 5)({})
print(" ".join(seen))
`
	cmd := exec.Command(python, "-I", "-c", script, pluginFile)
	cmd.Env = os.Environ()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := strings.TrimSpace(string(out)); got != "real phantom" {
		t.Fatalf("sessions = %q, want the caller's session first and HERMES_SESSION_ID only as the fallback", got)
	}
}

// TestRepositoryCopyIsCurrent keeps the plugin files checked into the
// repository identical to what the generator writes. Regenerate them with
// `go run ./cmd/peerchirp plugin export .` from the repository root.
func TestRepositoryCopyIsCurrent(t *testing.T) {
	root := filepath.Join("..", "..")
	for path, want := range Files(Options{Exe: "peerchirp"}) {
		got, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(path)))
		if err != nil {
			t.Fatalf("%s: %v (run `go run ./cmd/peerchirp plugin export .`)", path, err)
		}
		if !bytes.Equal(bytes.ReplaceAll(got, []byte("\r\n"), []byte("\n")), want) {
			t.Fatalf("%s is out of date (run `go run ./cmd/peerchirp plugin export .`)", path)
		}
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func TestClaudeWaitHook(t *testing.T) {
	files := Files(Options{Exe: "peerchirp"})
	var claudeHooks struct {
		Hooks map[string][]struct {
			Hooks []map[string]any `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(files[ClaudeDir+"/hooks/hooks.json"], &claudeHooks); err != nil {
		t.Fatal(err)
	}
	for ev, groups := range claudeHooks.Hooks {
		waits := 0
		for _, g := range groups {
			for _, h := range g.Hooks {
				cmd, _ := h["command"].(string)
				if !strings.HasSuffix(cmd, "hook claude "+WaitEvent) {
					if h["asyncRewake"] != nil {
						t.Fatalf("%s: only the wait hook may run in the background: %v", ev, h)
					}
					continue
				}
				waits++
				if h["asyncRewake"] != true || h["timeout"] != float64(WaitSeconds) {
					t.Fatalf("%s: wait hook must be asyncRewake with timeout %d: %v", ev, WaitSeconds, h)
				}
			}
		}
		want := 0
		if ev == "Stop" || ev == "SessionStart" {
			want = 1
		}
		if waits != want {
			t.Fatalf("%s has %d wait hooks, want %d", ev, waits, want)
		}
	}
	for path, b := range files {
		if strings.HasPrefix(path, CodexDir) && bytes.Contains(b, []byte("asyncRewake")) {
			t.Fatalf("%s: Codex must not get the background wait hook", path)
		}
	}
}

func TestCodexPreApprovesOnlyReplyAndReads(t *testing.T) {
	s := server(Options{Exe: "peerchirp"}, true)
	tools, _ := s["tools"].(map[string]any)
	if _, ok := tools["reply"]; !ok {
		t.Fatal("reply is not pre-approved")
	}
	for _, n := range []string{"send_message", "cancel_message", "get_session_history"} {
		if _, ok := tools[n]; ok {
			t.Fatalf("%s must keep the session's normal approval", n)
		}
	}
	if _, ok := server(Options{Exe: "peerchirp"}, false)["tools"]; ok {
		t.Fatal("Claude Code's entry must not carry Codex settings")
	}
}
