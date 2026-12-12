package install

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// fakeAgents replaces what Ensure touches with an in-memory computer.
type fakeAgents struct {
	exe       map[string]string // agent -> program path ("" = not installed)
	on        map[string]bool   // plugin installed and turned on
	onDisk    map[string]bool   // plugin files present
	installs  map[string]int
	trusts    int
	failNext  map[string]bool
	trustedBy string
	// Codex's config.toml: whether PeerChirp's hook trust is missing there,
	// and the file's stamp.
	trustMissing bool
	configStamp  string
}

func newFake(t *testing.T) *fakeAgents {
	t.Helper()
	t.Setenv("PEERCHIRP_HOME", t.TempDir())
	f := &fakeAgents{exe: map[string]string{}, on: map[string]bool{}, onDisk: map[string]bool{}, installs: map[string]int{}, failNext: map[string]bool{}}
	saved := []any{findAgent, isInstalled, isOnDisk, installAgent, trustHooks, codexTrust}
	t.Cleanup(func() {
		findAgent = saved[0].(func(string) (string, error))
		isInstalled = saved[1].(func(string) bool)
		isOnDisk = saved[2].(func(string) bool)
		installAgent = saved[3].(func(context.Context, string, string) []Step)
		trustHooks = saved[4].(func(context.Context, string) (int, error))
		codexTrust = saved[5].(func() (bool, string))
	})
	codexTrust = func() (bool, string) { return f.trustMissing, f.configStamp }
	findAgent = func(a string) (string, error) {
		if f.exe[a] == "" {
			return "", errors.New("not found")
		}
		return f.exe[a], nil
	}
	isInstalled = func(a string) bool { return f.on[a] }
	isOnDisk = func(a string) bool { return f.onDisk[a] }
	installAgent = func(_ context.Context, a, exe string) []Step {
		f.installs[a]++
		if f.failNext[a] {
			f.failNext[a] = false
			return []Step{{Agent: a, Action: "install plugin", Err: "agent busy"}}
		}
		f.on[a], f.onDisk[a] = true, true
		return []Step{{Agent: a, Action: "install plugin", Done: true}}
	}
	trustHooks = func(_ context.Context, exe string) (int, error) {
		f.trusts++
		f.trustedBy = exe
		return 5, nil
	}
	return f
}

// program makes a fake agent program file.
func (f *fakeAgents) program(t *testing.T, agent string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), agent+".exe")
	if err := os.WriteFile(p, []byte("v1"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.exe[agent] = p
	return p
}

// update changes the agent program as an agent update does.
func update(t *testing.T, p string) {
	t.Helper()
	if err := os.WriteFile(p, []byte("version two"), 0o755); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Minute)
	_ = os.Chtimes(p, later, later)
}

func actions(out []Outcome) map[string]string {
	m := map[string]string{}
	for _, o := range out {
		m[o.Agent] = o.Action
	}
	return m
}

func ensure(t *testing.T, exe string, force bool) map[string]string {
	t.Helper()
	out, err := Ensure(context.Background(), exe, force)
	if err != nil {
		t.Fatal(err)
	}
	return actions(out)
}

func TestEnsureSetsUpAnAgentInstalledLater(t *testing.T) {
	f := newFake(t)
	exe := `C:\PeerChirp\peerchirp.exe`
	f.program(t, "claude")
	got := ensure(t, exe, true)
	if got["claude"] != "installed" || got["codex"] != "not found" {
		t.Fatalf("setup: %v", got)
	}
	if got := ensure(t, exe, false); got["claude"] != "unchanged" {
		t.Fatalf("second check changed something: %v", got)
	}
	// Codex arrives after setup (say, its desktop app).
	f.program(t, "codex")
	got = ensure(t, exe, false)
	if got["codex"] != "installed" || f.installs["codex"] != 1 {
		t.Fatalf("new agent not set up: %v, installs %v", got, f.installs)
	}
	if f.trusts != 1 || f.trustedBy != exe {
		t.Fatalf("Codex hooks not trusted for this binary: %d by %q", f.trusts, f.trustedBy)
	}
	if got := ensure(t, exe, false); got["codex"] != "unchanged" || f.installs["codex"] != 1 || f.trusts != 1 {
		t.Fatalf("settled setup changed again: %v", got)
	}
}

func TestEnsureRefreshesPluginsWhenPeerChirpMoves(t *testing.T) {
	f := newFake(t)
	f.program(t, "claude")
	ensure(t, `C:\old\peerchirp.exe`, true)
	if got := ensure(t, `C:\new\peerchirp.exe`, false); got["claude"] != "refreshed" || f.installs["claude"] != 2 {
		t.Fatalf("plugin not refreshed: %v", got)
	}
}

func TestEnsureRepairsAPluginAnAgentUpdateDropped(t *testing.T) {
	f := newFake(t)
	exe := `C:\PeerChirp\peerchirp.exe`
	p := f.program(t, "codex")
	ensure(t, exe, true)
	update(t, p)
	f.onDisk["codex"] = false // the update cleared the plugin cache
	if got := ensure(t, exe, false); got["codex"] != "repaired" || f.installs["codex"] != 2 {
		t.Fatalf("plugin not repaired: %v", got)
	}
	// An update that keeps the plugin: only the hook trust is checked.
	update(t, p)
	os.WriteFile(p, []byte("version three!"), 0o755)
	if got := ensure(t, exe, false); got["codex"] != "checked" || f.installs["codex"] != 2 || f.trusts != 3 {
		t.Fatalf("update with the plugin kept: %v, installs %d, trusts %d", got, f.installs["codex"], f.trusts)
	}
}

func TestEnsureLeavesAPluginThePersonRemovedAlone(t *testing.T) {
	f := newFake(t)
	exe := `C:\PeerChirp\peerchirp.exe`
	p := f.program(t, "claude")
	ensure(t, exe, true)
	f.on["claude"] = false // turned off in Claude Code's /plugin menu
	if got := ensure(t, exe, false); got["claude"] != "left alone" {
		t.Fatalf("removed plugin not left alone: %v", got)
	}
	// A later agent update must not bring it back either.
	update(t, p)
	if got := ensure(t, exe, false); got["claude"] != "left alone" || f.installs["claude"] != 1 {
		t.Fatalf("plugin re-added after an update: %v", got)
	}
	// Setup, run on purpose, adds it again.
	if got := ensure(t, exe, true); got["claude"] != "installed" {
		t.Fatalf("setup did not re-add: %v", got)
	}
	if got := ensure(t, exe, false); got["claude"] != "unchanged" {
		t.Fatalf("after setup: %v", got)
	}
}

func TestEnsureRespectsUninstall(t *testing.T) {
	f := newFake(t)
	exe := `C:\PeerChirp\peerchirp.exe`
	f.program(t, "hermes")
	ensure(t, exe, true)
	f.on["hermes"], f.onDisk["hermes"] = false, false
	if err := MarkRemoved("hermes"); err != nil {
		t.Fatal(err)
	}
	if got := ensure(t, exe, false); got["hermes"] != "left alone" || f.installs["hermes"] != 1 {
		t.Fatalf("uninstalled agent touched: %v", got)
	}
}

func TestEnsureRetriesAFailureLater(t *testing.T) {
	f := newFake(t)
	exe := `C:\PeerChirp\peerchirp.exe`
	f.program(t, "claude")
	f.failNext["claude"] = true
	out, _ := Ensure(context.Background(), exe, false)
	if actions(out)["claude"] != "failed" || out[0].Err == "" {
		t.Fatalf("failure not reported: %+v", out[0])
	}
	if got := ensure(t, exe, false); got["claude"] != "unchanged" || f.installs["claude"] != 1 {
		t.Fatalf("retried at once: %v", got)
	}
	rec := loadRecord()
	r := rec.Agents["claude"]
	r.At = r.At.Add(-2 * retryAfter)
	rec.Agents["claude"] = r
	saveRecord(rec)
	if got := ensure(t, exe, false); got["claude"] != "repaired" || f.installs["claude"] != 2 {
		t.Fatalf("not retried after the wait: %v", got)
	}
}

func TestEnsureIsSerialised(t *testing.T) {
	newFake(t)
	unlock, err := lockSetup(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Ensure(context.Background(), "peerchirp", false); !errors.Is(err, ErrBusy) {
		t.Fatalf("second setup ran while the first held the lock: %v", err)
	}
	unlock()
	if _, err := Ensure(context.Background(), "peerchirp", false); err != nil {
		t.Fatal(err)
	}
}

func TestOrigin(t *testing.T) {
	for exe, want := range map[string]string{
		`C:\Users\a\.vscode\extensions\anthropic.claude-code-2.1.340-win32-x64\resources\native-binary\claude.exe`: "VS Code extension",
		`/home/a/.cursor/extensions/openai.chatgpt-1.2.3/bin/linux-x86_64/codex`:                                   "Cursor extension",
		`C:\Program Files\WindowsApps\OpenAI.Codex_26.1123.12889.0_x64__2p2nqsd0c76g0\app\resources\codex.exe`:     "Codex app",
		`/Applications/Codex.app/Contents/Resources/codex`:                                                         "Codex app",
		`C:\Users\a\AppData\Roaming\Claude\claude-code\2.1.340\claude.exe`:                                         "Claude desktop app",
		`C:\Users\a\AppData\Local\Programs\antigravity\Antigravity.exe`:                                            "Antigravity app",
		`C:\Users\a\AppData\Roaming\npm\node_modules\@openai\codex\vendor\codex.exe`:                               "command line",
	} {
		if got := Origin(exe); got != want {
			t.Errorf("Origin(%s) = %q, want %q", exe, got, want)
		}
	}
}

// Something rewrote Codex's settings without PeerChirp's hook trust: the next
// check trusts the hooks again, once per change of the file.
func TestEnsureRestoresCodexHookTrustThatWentMissing(t *testing.T) {
	f := newFake(t)
	exe := `C:\PeerChirp\peerchirp.exe`
	f.program(t, "codex")
	f.configStamp = "after setup"
	ensure(t, exe, true)
	if got := ensure(t, exe, false); got["codex"] != "unchanged" || f.trusts != 1 {
		t.Fatalf("trust present: %v, trusts %d", got, f.trusts)
	}
	f.trustMissing, f.configStamp = true, "rewritten by another program"
	if got := ensure(t, exe, false); got["codex"] != "checked" || f.trusts != 2 {
		t.Fatalf("trust gone: %v, trusts %d", got, f.trusts)
	}
	// Trusting did not bring the records back and the file did not change
	// since: no new attempt on every check.
	if got := ensure(t, exe, false); got["codex"] != "unchanged" || f.trusts != 2 {
		t.Fatalf("retried without a change: %v, trusts %d", got, f.trusts)
	}
	f.configStamp = "rewritten again"
	if got := ensure(t, exe, false); got["codex"] != "checked" || f.trusts != 3 {
		t.Fatalf("file changed again: %v, trusts %d", got, f.trusts)
	}
}
