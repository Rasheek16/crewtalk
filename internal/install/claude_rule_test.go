package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestClaudeReplyRuleKeepsTheUsersSettings(t *testing.T) {
	t.Setenv("PEERCHIRP_HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "settings.json")
	before := "{\n  \"model\": \"opus\",\n  \"permissions\": {\n    \"deny\": [\n      \"Bash(rm -rf <dir> && echo)\"\n    ],\n    \"allow\": [\n      \"Bash(npm test)\"\n    ],\n    \"defaultMode\": \"auto\"\n  },\n  \"theme\": \"dark\"\n}\n"
	if err := os.WriteFile(path, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := allowClaudeReply(path); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	got := string(b)
	want := "{\n  \"model\": \"opus\",\n  \"permissions\": {\n    \"deny\": [\n      \"Bash(rm -rf <dir> && echo)\"\n    ],\n    \"allow\": [\n      \"Bash(npm test)\",\n      \"" + ClaudeReplyRule + "\"\n    ],\n    \"defaultMode\": \"auto\"\n  },\n  \"theme\": \"dark\"\n}\n"
	if got != want {
		t.Fatalf("settings changed beyond the rule:\n%s", got)
	}
	// Adding it again changes nothing.
	if err := allowClaudeReply(path); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != want {
		t.Fatalf("added twice:\n%s", b)
	}
	if err := removeClaudeReply(path); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != before {
		t.Fatalf("not restored:\n%s", b)
	}
}

func TestClaudeReplyRuleOnAFileWithoutPermissions(t *testing.T) {
	t.Setenv("PEERCHIRP_HOME", t.TempDir())
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	if err := allowClaudeReply(path); err != nil { // no file yet
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); !strings.Contains(string(b), ClaudeReplyRule) {
		t.Fatalf("not added: %s", b)
	}
	if err := removeClaudeReply(path); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); strings.TrimSpace(string(b)) != "{}" {
		t.Fatalf("left behind: %s", b)
	}
	os.WriteFile(path, []byte(`{"model":"opus"}`), 0o600)
	if err := allowClaudeReply(path); err != nil {
		t.Fatal(err)
	}
	if err := removeClaudeReply(path); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); strings.TrimSpace(string(b)) != "{\n  \"model\": \"opus\"\n}" {
		t.Fatalf("not restored: %s", b)
	}
	// Removing from a file that never had it does not touch it.
	other := filepath.Join(dir, "other.json")
	os.WriteFile(other, []byte(`{"a":1}`), 0o600)
	if err := removeClaudeReply(other); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(other); string(b) != `{"a":1}` {
		t.Fatalf("rewritten: %s", b)
	}
}

func TestClaudeReplyRuleLeavesBrokenSettingsAlone(t *testing.T) {
	t.Setenv("PEERCHIRP_HOME", t.TempDir())
	for _, body := range []string{`{"model": "opus",`, `[1,2]`, `{"permissions": "ask"}`, `{"permissions": {"allow": "x"}}`, `{"a":1} {"b":2}`} {
		path := filepath.Join(t.TempDir(), "settings.json")
		os.WriteFile(path, []byte(body), 0o600)
		if err := allowClaudeReply(path); err == nil {
			t.Errorf("%s: no error", body)
		}
		if b, _ := os.ReadFile(path); string(b) != body {
			t.Errorf("%s: rewritten to %s", body, b)
		}
	}
}
