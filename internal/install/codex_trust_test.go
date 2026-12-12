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

[hooks.state."peerchirp@peerchirp:plugin.json#hooks[0]:post_tool_use:0:0"]
enabled = true
trusted_hash = "sha256:79cd"

[hooks.state."other@market:plugin.json#hooks[0]:stop:0:0"]
enabled = true
trusted_hash = "sha256:aaaa"

[hooks.state . "peerchirp@peerchirp:plugin.json#hooks[0]:stop:0:0"] # trusted by setup
enabled = true
trusted_hash = "sha256:d998"

[hooks.state]
"peerchirp@peerchirp:plugin.json#hooks[0]:session_start:0:0" = { enabled = true, trusted_hash = "sha256:6b36" }
"other@market:plugin.json#hooks[0]:session_start:0:0" = { enabled = false }

[hooks]
state."peerchirp@peerchirp:plugin.json#hooks[0]:session_end:0:0" = { enabled = true }

[profiles.notes]
developer_instructions = """
[hooks.state]
"peerchirp@peerchirp:plugin.json#hooks[0]:stop:0:0" = { enabled = true }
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
"peerchirp@peerchirp:plugin.json#hooks[0]:stop:0:0" = { enabled = true }
"""

[mcp_servers.launchfx]
command = "node"
`

func TestWithoutHookTrustRemovesOnlyPeerChirpsEntries(t *testing.T) {
	got, n := withoutHookTrust(trustBefore, "peerchirp@peerchirp")
	if n != 4 {
		t.Errorf("removed %d entries, want 4", n)
	}
	if got != trustAfter {
		t.Fatalf("got:\n%s\nwant:\n%s", got, trustAfter)
	}
	if again, n := withoutHookTrust(got, "peerchirp@peerchirp"); n != 0 || again != got {
		t.Fatalf("a second pass changed the file (%d)", n)
	}
}

func TestRemoveCodexHookTrustKeepsABackup(t *testing.T) {
	t.Setenv("PEERCHIRP_HOME", t.TempDir())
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
	backups, _ := filepath.Glob(filepath.Join(os.Getenv("PEERCHIRP_HOME"), "backups", "*config.toml*"))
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
	if again, _ := filepath.Glob(filepath.Join(os.Getenv("PEERCHIRP_HOME"), "backups", "*")); len(again) != 1 {
		t.Fatalf("a removal with nothing to remove made a backup: %v", again)
	}
	if err := removeCodexHookTrust(filepath.Join(t.TempDir(), "missing.toml")); err != nil {
		t.Fatalf("a missing file: %v", err)
	}
}

// An agent whose program is not found, such as Hermes installed outside
// PATH, still has its plugin removed by a plain "peerchirp uninstall".
func TestUninstallTargetsDoNotNeedTheAgentsProgram(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("PEERCHIRP_HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	t.Setenv("PEERCHIRP_ANTIGRAVITY_HOME", t.TempDir())
	t.Setenv("PEERCHIRP_ANTIGRAVITY_CONFIG", t.TempDir())
	hermesHome := t.TempDir()
	t.Setenv("HERMES_HOME", hermesHome)
	if got := UninstallTargets(); len(got) != 0 {
		t.Fatalf("nothing installed, yet targets %v", got)
	}
	dir := filepath.Join(hermesHome, "plugins", "peerchirp")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plugin.yaml"), []byte("name: peerchirp\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := UninstallTargets(); !slices.Equal(got, []string{"hermes"}) {
		t.Fatalf("targets %v, want [hermes]", got)
	}
}
