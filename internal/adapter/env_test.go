package adapter

import (
	"os"
	"testing"
)

func TestSessionVar(t *testing.T) {
	for _, k := range []string{"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_SESSION_ID", "CLAUDE_CODE_SESSION_ATTENDED",
		"CREWTALK_LAUNCH_TOKEN", "CREWTALK_HERMES_SESSION", "PEERCHIRP_HERMES_SESSION",
		"CLAUDE_CODE_MESSAGING_TOKEN", "CLAUDE_CODE_CHILD_SESSION", "CLAUDE_CODE_HOST_OFFERS_DEVICE_MCP", "claude_code_entrypoint",
		"CODEX_SANDBOX", "CODEX_SANDBOX_NETWORK_DISABLED", "CODEX_THREAD_ID", "CODEX_INTERNAL_ORIGINATOR_OVERRIDE",
		"HERMES_SESSION_ID", "ANTIGRAVITY_CONVERSATION_ID", "ANTIGRAVITY_CSRF_TOKEN", "PEERCHIRP_LAUNCH_TOKEN"} {
		if !SessionVar(k) {
			t.Errorf("%s describes a session", k)
		}
	}
	for _, k := range []string{"PATH", "CLAUDE_CONFIG_DIR", "CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_GIT_BASH_PATH",
		"CODEX_HOME", "CODEX_API_KEY", "HERMES_HOME", "ANTHROPIC_API_KEY", "PEERCHIRP_HOME"} {
		if SessionVar(k) {
			t.Errorf("%s is the person's own setup", k)
		}
	}
	got := CleanEnv([]string{"PATH=/bin", "CLAUDE_CODE_ENTRYPOINT=claude-desktop", "CLAUDE_CONFIG_DIR=/c", "=C:=C:/x", "CODEX_SANDBOX=seatbelt"})
	if len(got) != 3 || got[0] != "PATH=/bin" || got[1] != "CLAUDE_CONFIG_DIR=/c" {
		t.Fatalf("CleanEnv = %q", got)
	}
	t.Setenv("CLAUDE_CODE_ENTRYPOINT", "claude-desktop")
	t.Setenv("CLAUDE_CONFIG_DIR", "/kept")
	ForgetLauncher()
	if _, ok := os.LookupEnv("CLAUDE_CODE_ENTRYPOINT"); ok || os.Getenv("CLAUDE_CONFIG_DIR") != "/kept" {
		t.Fatal("ForgetLauncher")
	}
}
