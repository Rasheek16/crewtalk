package adapter

import (
	"os"
	"strings"
)

// The variables an agent sets for its own running session, so that the
// programs it starts (its tools, hooks and MCP servers) know which session
// they belong to. PeerChirp's daemon is started by whichever of those
// programs needs it first, so it would pass them on to every agent it runs:
// a Claude Code session started for Codex would then claim to be that
// Claude Code window (its entrypoint, session id, messaging socket and
// token), or a Codex turn would run under another thread's sandbox flags.
// SessionVar matches them; ForgetLauncher and CleanEnv remove them.
var (
	sessionVars = map[string]bool{
		// Claude Code, and the Claude desktop app that hosts it.
		"CLAUDECODE": true, "CLAUDE_PID": true, "CLAUDE_EFFORT": true, "CLAUDE_PROJECT_DIR": true,
		"CLAUDE_AGENT_SDK_VERSION": true, "CLAUDE_CODE_ENTRYPOINT": true, "CLAUDE_CODE_ENTRYPOINT_ON_REQUESTS": true,
		"CLAUDE_CODE_EXECPATH": true, "CLAUDE_CODE_SSE_PORT": true, "CLAUDE_CODE_SIDE_CHAT": true,
		"CLAUDE_CODE_OFF_PERSONS_MACHINE": true, "CLAUDE_CODE_PROCESS_WRAPPER": true,
		"CLAUDE_CODE_ENVIRONMENT_KIND": true, "CLAUDE_CODE_STARTER_READS_FOLDER_SETTINGS": true,
		"CLAUDE_CODE_SESSIONS_OAUTH_TOKEN": true, "CLAUDE_CODE_AUTOUPDATER_DISABLED_BY_HOST": true,
		// Codex.
		"CODEX_SESSION_ID": true, "CODEX_THREAD_ID": true, "CODEX_INTERNAL_ORIGINATOR_OVERRIDE": true,
		"CODEX_NETWORK_POLICY_VIOLATION": true, "CODEX_STARTING_DIFF": true,
		// Hermes.
		"HERMES_GATEWAY_SESSION": true, "HERMES_CRON_SESSION": true,
		// Antigravity: the conversation, and the app's language server.
		"ANTIGRAVITY_CONVERSATION_ID": true, "ANTIGRAVITY_ROOT_CONVERSATION_ID": true,
		"ANTIGRAVITY_TRAJECTORY_ID": true, "ANTIGRAVITY_LS_ADDRESS": true, "ANTIGRAVITY_CSRF_TOKEN": true,
		"ANTIGRAVITY_SERVER_CSRF_TOKEN": true, "ANTIGRAVITY_AGENT": true, "ANTIGRAVITY_HUB_HTTP_PORT": true,
		"ANTIGRAVITY_CONTROL_IN": true, "ANTIGRAVITY_CONTROL_OUT": true, "ANTIGRAVITY_PLUGIN_CLI_TOKEN": true,
		// A PeerChirp-driven turn's own launch token and Hermes session.
		"PEERCHIRP_LAUNCH_TOKEN": true, "PEERCHIRP_HERMES_SESSION": true,
		// An older session may still carry these during an upgrade.
		"CREWTALK_LAUNCH_TOKEN": true, "CREWTALK_HERMES_SESSION": true,
	}
	sessionVarPrefixes = []string{
		"CLAUDE_CODE_SESSION_", "CLAUDE_CODE_CHILD_", "CLAUDE_CODE_BRIDGE_", "CLAUDE_CODE_MESSAGING_",
		"CLAUDE_CODE_HOST_", "CLAUDE_CODE_DESKTOP_", "CLAUDE_CODE_SKIP_PLUGIN_", "CLAUDE_CODE_EMIT_",
		"CODEX_SANDBOX", "CODEX_NETWORK_PROXY_", "CODEX_WINDOWS_SANDBOX_",
		"HERMES_SESSION_",
		"ANTIGRAVITY_SIDECAR_",
	}
)

// SessionVar reports whether an environment variable describes the agent
// session a program was started from, rather than the person's own setup
// (such as CLAUDE_CONFIG_DIR, CODEX_HOME or an API key, which stay).
func SessionVar(name string) bool {
	name = strings.ToUpper(name)
	if sessionVars[name] {
		return true
	}
	for _, p := range sessionVarPrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// CleanEnv returns env without the session variables.
func CleanEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if k, _, _ := strings.Cut(kv, "="); k == "" || !SessionVar(k) {
			out = append(out, kv)
		}
	}
	return out
}

// ForgetLauncher removes the session variables from this process, so the
// agents it starts do not inherit the session that started it.
func ForgetLauncher() {
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); k != "" && SessionVar(k) {
			_ = os.Unsetenv(k)
		}
	}
}
