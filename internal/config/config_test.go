package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInWorkspace(t *testing.T) {
	root := t.TempDir()
	ws := filepath.Join(root, "proj")
	os.MkdirAll(filepath.Join(ws, "sub"), 0o700)
	c := Config{Workspaces: []string{ws}}
	cases := map[string]bool{
		ws:                              true,
		filepath.Join(ws, "sub"):        true,
		ws + "2":                        false,
		root:                            false,
		"":                              false,
		filepath.Join(ws, "..", "proj"): true,
		filepath.Join(ws, "..", "x"):    false,
	}
	for dir, want := range cases {
		if got := c.InWorkspace(dir); got != want {
			t.Errorf("InWorkspace(%q) = %v, want %v", dir, got, want)
		}
	}
	if !(Config{}).InWorkspace(ws) || !(Config{}).InWorkspace("") {
		t.Error("with no workspace list every session must be reachable")
	}
}

func TestRules(t *testing.T) {
	c := Config{Rules: []Rule{{From: "claude:*", To: "codex:abc"}}}
	if !c.Allowed("claude:1", "codex:abc") || c.Allowed("codex:1", "codex:abc") || c.Allowed("claude:1", "codex:def") {
		t.Fatal("rule matching wrong")
	}
}

func TestLoadMergesPartialFile(t *testing.T) {
	t.Setenv("CREWTALK_HOME", t.TempDir())
	os.WriteFile(File(), []byte(`{"workspaces":["x"],"auto_wake":false,"limits":{"max_conversation_depth":3}}`), 0o600)
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.AutoWake || c.Limits.MaxDepth != 3 || c.Limits.MaxMessagesPerConv != Default().Limits.MaxMessagesPerConv || !c.AllowNewSessions {
		t.Fatalf("merge wrong: %+v", c)
	}
}
