package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAntigravityGrantsKeepTheAppsSettings(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PEERCHIRP_HOME", t.TempDir())
	path := filepath.Join(dir, "config.json")
	orig := "{\n  \"plugins\": {\n    \"swarm\": {\n      \"enabled\": true\n    }\n  },\n  \"userSettings\": {\n    \"autoExecutionPolicy\": \"AUTO\",\n    \"globalPermissionGrants\": {\n      \"allow\": [\n        \"mcp(other_server/tool)\"\n      ]\n    }\n  }\n}"
	if err := os.WriteFile(path, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := allowAntigravityTools(path); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	s := string(b)
	for _, g := range append(AntigravityGrants(), "mcp(other_server/tool)", `"autoExecutionPolicy": "AUTO"`, `"swarm"`) {
		if !strings.Contains(s, g) {
			t.Fatalf("missing %s in:\n%s", g, s)
		}
	}
	if !strings.Contains(s, "mcp(peerchirp_peerchirp/reply)") || strings.Contains(s, "send_message") {
		t.Fatalf("wrong grants:\n%s", s)
	}
	if strings.Index(s, `"plugins"`) > strings.Index(s, `"userSettings"`) || strings.HasSuffix(s, "\n") {
		t.Fatalf("order or ending changed:\n%s", s)
	}
	if err := allowAntigravityTools(path); err != nil {
		t.Fatal(err)
	}
	if b2, _ := os.ReadFile(path); string(b2) != s {
		t.Fatal("adding the grants twice changed the file")
	}
	if err := removeAntigravityTools(path); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != orig {
		t.Fatalf("removing the grants did not restore the file:\n%s", b)
	}
}

func TestAntigravityGrantsOnFreshSettings(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PEERCHIRP_HOME", t.TempDir())
	path := filepath.Join(dir, "config.json")
	orig := "{\n  \"plugins\": {}\n}\n"
	if err := os.WriteFile(path, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := allowAntigravityTools(path); err != nil {
		t.Fatal(err)
	}
	if err := removeAntigravityTools(path); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != orig {
		t.Fatalf("got:\n%s", b)
	}
}

func TestAntigravityPluginTurnedOffInTheApp(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("PEERCHIRP_ANTIGRAVITY_CONFIG", cfg)
	t.Setenv("PEERCHIRP_HOME", t.TempDir())
	if Installed("antigravity") {
		t.Fatal("installed before install")
	}
	if err := copyAntigravityPlugin(options("peerchirp")); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"plugin.json", "hooks.json", "mcp_config.json", "rules/AGENTS.md", "skills/peerchirp/SKILL.md"} {
		if _, err := os.Stat(filepath.Join(cfg, "plugins", "peerchirp", filepath.FromSlash(f))); err != nil {
			t.Fatalf("missing %s", f)
		}
	}
	if !Installed("antigravity") {
		t.Fatal("not installed after install")
	}
	_ = os.WriteFile(filepath.Join(cfg, "config.json"), []byte(`{"plugins":{"peerchirp":{"enabled":false}}}`), 0o600)
	if Installed("antigravity") {
		t.Fatal("a plugin the person turned off counts as installed")
	}
	if err := removeAntigravityPlugin(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(cfg, "plugins", "peerchirp")); !os.IsNotExist(err) {
		t.Fatalf("plugin folder left behind: %v", err)
	}
}
