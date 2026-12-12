package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTrustSettingAfterRename(t *testing.T) {
	t.Setenv("PEERCHIRP_HOME", t.TempDir())
	for _, tc := range []struct {
		data string
		want bool
	}{
		{`{"trust_crewtalk_tools":false}`, false},
		{`{"trust_crewtalk_tools":false,"trust_peerchirp_tools":true}`, true},
		{`{"trust_crewtalk_tools":true,"trust_peerchirp_tools":false}`, false},
	} {
		if err := os.WriteFile(File(), []byte(tc.data), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load()
		if err != nil || cfg.TrustPeerChirpTools != tc.want {
			t.Fatalf("Load(%s) got trust=%t, err=%v", tc.data, cfg.TrustPeerChirpTools, err)
		}
	}
}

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
	t.Setenv("PEERCHIRP_HOME", t.TempDir())
	os.WriteFile(File(), []byte(`{"workspaces":["x"],"auto_wake":false,"limits":{"max_conversation_depth":3}}`), 0o600)
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.AutoWake || c.Limits.MaxDepth != 3 || c.Limits.MaxMessagesPerConv != Default().Limits.MaxMessagesPerConv || !c.AllowNewSessions {
		t.Fatalf("merge wrong: %+v", c)
	}
}
