package install

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

const trustBefore = `model = "gpt-5"

[[skills.config]]
path = 'C:\Users\a\.codex\skills\x\SKILL.md'
enabled = false

[hooks.state."crewtalk@crewtalk:plugin.json#hooks[0]:post_tool_use:0:0"]
enabled = true
trusted_hash = "sha256:79cd"

[hooks.state."other@market:plugin.json#hooks[0]:stop:0:0"]
enabled = true
trusted_hash = "sha256:aaaa"

[hooks.state . "crewtalk@crewtalk:plugin.json#hooks[0]:stop:0:0"] # trusted by setup
enabled = true
trusted_hash = "sha256:d998"

[hooks.state]
"crewtalk@crewtalk:plugin.json#hooks[0]:session_start:0:0" = { enabled = true, trusted_hash = "sha256:6b36" }
"other@market:plugin.json#hooks[0]:session_start:0:0" = { enabled = false }

[hooks]
state."crewtalk@crewtalk:plugin.json#hooks[0]:session_end:0:0" = { enabled = true }

[profiles.notes]
developer_instructions = """
[hooks.state]
"crewtalk@crewtalk:plugin.json#hooks[0]:stop:0:0" = { enabled = true }
"""

[mcp_servers.launchfx]
command = "node"
`

const trustAfter = `model = "gpt-5"

[[skills.config]]
path = 'C:\Users\a\.codex\skills\x\SKILL.md'
enabled = false

[hooks.state."other@market:plugin.json#hooks[0]:stop:0:0"]
enabled = true
trusted_hash = "sha256:aaaa"

[hooks.state]
"other@market:plugin.json#hooks[0]:session_start:0:0" = { enabled = false }

[hooks]

[profiles.notes]
developer_instructions = """
[hooks.state]
"crewtalk@crewtalk:plugin.json#hooks[0]:stop:0:0" = { enabled = true }
"""

[mcp_servers.launchfx]
command = "node"
`

func TestWithoutHookTrustRemovesOnlyCrewtalksEntries(t *testing.T) {
	got, n := withoutHookTrust(trustBefore, "crewtalk@crewtalk")
	if n != 4 {
		t.Errorf("removed %d entries, want 4", n)
	}
	if got != trustAfter {
		t.Fatalf("got:\n%s\nwant:\n%s", got, trustAfter)
	}
	if again, n := withoutHookTrust(got, "crewtalk@crewtalk"); n != 0 || again != got {
		t.Fatalf("a second pass changed the file (%d)", n)
	}
}

func TestRemoveCodexHookTrustKeepsABackup(t *testing.T) {
	t.Setenv("CREWTALK_HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(trustBefore), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := removeCodexHookTrust(path); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != trustAfter {
		t.Fatalf("file after removal:\n%s", b)
	}
	backups, _ := filepath.Glob(filepath.Join(os.Getenv("CREWTALK_HOME"), "backups", "*config.toml*"))
	if len(backups) != 1 {
		t.Fatalf("backups %v", backups)
	}
	if b, _ := os.ReadFile(backups[0]); string(b) != trustBefore {
		t.Fatal("the backup is not the file as it was")
	}
	// Nothing left to remove: the file and the backups stay as they are.
	if err := removeCodexHookTrust(path); err != nil {
		t.Fatal(err)
	}
	if again, _ := filepath.Glob(filepath.Join(os.Getenv("CREWTALK_HOME"), "backups", "*")); len(again) != 1 {
		t.Fatalf("a removal with nothing to remove made a backup: %v", again)
	}
	if err := removeCodexHookTrust(filepath.Join(t.TempDir(), "missing.toml")); err != nil {
		t.Fatalf("a missing file: %v", err)
	}
}

// An agent whose program is not found, such as Hermes installed outside
// PATH, still has its plugin removed by a plain "crewtalk uninstall".
func TestUninstallTargetsDoNotNeedTheAgentsProgram(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("CREWTALK_HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	t.Setenv("CREWTALK_ANTIGRAVITY_HOME", t.TempDir())
	t.Setenv("CREWTALK_ANTIGRAVITY_CONFIG", t.TempDir())
	hermesHome := t.TempDir()
	t.Setenv("HERMES_HOME", hermesHome)
	if got := UninstallTargets(); len(got) != 0 {
		t.Fatalf("nothing installed, yet targets %v", got)
	}
	dir := filepath.Join(hermesHome, "plugins", "crewtalk")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plugin.yaml"), []byte("name: crewtalk\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := UninstallTargets(); !slices.Equal(got, []string{"hermes"}) {
		t.Fatalf("targets %v, want [hermes]", got)
	}
}
