package protocol

import "time"

// SessionInfo is a registry record for one native agent session. The native
// agent remains the owner of the conversation; Crewtalk stores only metadata.
type SessionInfo struct {
	UID          string         `json:"id"`
	Provider     string         `json:"provider"`
	NativeID     string         `json:"native_id"`
	Profile      string         `json:"profile,omitempty"`
	Title        string         `json:"title,omitempty"`
	Cwd          string         `json:"cwd,omitempty"`
	CreatedAt    *time.Time     `json:"created_at,omitempty"`
	LastActivity *time.Time     `json:"last_activity,omitempty"`
	State        SessionState   `json:"state"`
	StateSource  string         `json:"state_source,omitempty"`
	Capabilities []string       `json:"capabilities,omitempty"`
	Model        string         `json:"model,omitempty"`
	Meta         map[string]any `json:"meta,omitempty"`
	Preview      string         `json:"preview,omitempty"`
	// Open says how a person opens the session in the agent's own terminal
	// and app; get_session fills it in.
	Open      []OpenHint `json:"open,omitempty"`
	Reachable bool       `json:"reachable"`
	Managed   bool       `json:"managed"`
	PID       int        `json:"pid,omitempty"`
}

// OpenHint is one way to open a session: Where names the place (a terminal,
// an app), How is the command or where to look, and Link, if any, is the
// app's own link that opens the session (crewtalk open uses it).
type OpenHint struct {
	Where string `json:"where"`
	How   string `json:"how"`
	Link  string `json:"link,omitempty"`
}

// HistoryItem is one entry of a session's native conversation history.
type HistoryItem struct {
	Role string     `json:"role"` // user | assistant | tool | system
	Text string     `json:"text"`
	At   *time.Time `json:"at,omitempty"`
}

// History is a page of native conversation history.
type History struct {
	Session    string        `json:"session"`
	Items      []HistoryItem `json:"items"`
	NextCursor string        `json:"next_cursor,omitempty"`
	Total      int           `json:"total"`
}

// Event is one entry in a message's audit trail.
type Event struct {
	At     time.Time `json:"at"`
	Kind   string    `json:"kind"`
	Detail string    `json:"detail,omitempty"`
}

// Caller is the authenticated identity of a tool caller, established by the
// runtime integration (environment set by the native agent runtime or a
// Crewtalk launch token) and never by the model.
type Caller struct {
	Provider    string `json:"provider,omitempty"`
	Session     string `json:"session,omitempty"`
	LaunchToken string `json:"launch_token,omitempty"`
	AgentPID    int    `json:"agent_pid,omitempty"`
	// AncestorProvider is the agent found as the nearest agent process
	// above the caller. A launch token counts only when it was issued for
	// a session of this agent: tokens are environment variables, and they
	// leak into any other agent the launched one starts.
	AncestorProvider string `json:"ancestor_provider,omitempty"`
	Cwd              string `json:"cwd,omitempty"`
	Source           string `json:"source,omitempty"`
}

// IdentityEnv lists variables that carry an agent session's identity.
// Processes Crewtalk starts must not inherit them from whoever started Crewtalk.
var IdentityEnv = []string{"CLAUDE_CODE_SESSION_ID", "CLAUDE_PID", "CLAUDECODE", "CODEX_THREAD_ID", "HERMES_SESSION_ID", "CREWTALK_LAUNCH_TOKEN", "CREWTALK_HERMES_SESSION"}
