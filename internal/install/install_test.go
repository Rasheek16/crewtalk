package install

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHooksAddAndRemovePreserveOtherEntries(t *testing.T) {
	t.Setenv("PEERCHIRP_HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "settings.json")
	orig := `{"model":"opus","hooks":{"Stop":[{"matcher":"","hooks":[{"type":"command","command":"notify-send done"}]}]}}`
	os.WriteFile(path, []byte(orig), 0o600)

	if err := addHooks(path, "claude", `C:\tools\peerchirp.exe`); err != nil {
		t.Fatal(err)
	}
	if err := addHooks(path, "claude", `C:\tools\peerchirp.exe`); err != nil { // idempotent
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if strings.Count(string(b), "hook claude Stop") != 1 {
		t.Fatalf("hooks duplicated:\n%s", b)
	}
	if !strings.Contains(string(b), "notify-send done") || !strings.Contains(string(b), `"model": "opus"`) {
		t.Fatalf("existing settings lost:\n%s", b)
	}
	if err := removeHooks(path, "claude"); err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	b, _ = os.ReadFile(path)
	json.Unmarshal(b, &m)
	if strings.Contains(string(b), "peerchirp") || !strings.Contains(string(b), "notify-send done") {
		t.Fatalf("uninstall wrong:\n%s", b)
	}
	backups, _ := filepath.Glob(filepath.Join(os.Getenv("PEERCHIRP_HOME"), "backups", "*.bak"))
	if len(backups) == 0 {
		t.Fatal("no backup written")
	}
}

func TestInvalidJSONIsLeftUntouched(t *testing.T) {
	t.Setenv("PEERCHIRP_HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "hooks.json")
	os.WriteFile(path, []byte("{not json"), 0o600)
	if err := addHooks(path, "codex", "peerchirp"); err == nil {
		t.Fatal("expected an error")
	}
	b, _ := os.ReadFile(path)
	if string(b) != "{not json" {
		t.Fatal("file was modified")
	}
}

// addHooks writes the settings-file hooks earlier versions installed, so the
// tests can check that removing them keeps everything else.
func addHooks(path, provider, exe string) error {
	m, err := readJSON(path)
	if err != nil {
		return err
	}
	if err := backup(path); err != nil {
		return err
	}
	stripHooks(m, provider)
	hooks, _ := m["hooks"].(map[string]any)
	if hooks == nil {
		hooks = map[string]any{}
	}
	for _, ev := range Events {
		groups, _ := hooks[ev].([]any)
		groups = append(groups, map[string]any{"matcher": "", "hooks": []any{map[string]any{"type": "command", "command": HookCommand(exe, provider, ev), "timeout": 15}}})
		hooks[ev] = groups
	}
	m["hooks"] = hooks
	return writeJSON(path, m)
}
