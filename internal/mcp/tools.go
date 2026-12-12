package mcp

type tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	Annotations map[string]any `json:"annotations,omitempty"`
	method      string
}

// ReadOnly lists the tools that only read PeerChirp's state. With reply, they
// are the tools agents may run without asking the person (see
// PreApproved); sending, cancelling and reading another session's
// conversation stay under the agent's normal approval.
var ReadOnly = []string{"whoami", "list_agents", "get_agent_capabilities", "list_sessions", "search_sessions", "get_session", "get_inbox", "get_message_status", "get_conversation", "wait_for_messages"}

// PreApproved lists the tools the Codex plugin marks as approved: answering
// a message sent to the session, and reading PeerChirp's own state. Without
// this, Codex's automatic approval review refuses replies to other agent
// sessions as disclosures to an untrusted party.
func PreApproved() []string { return append([]string{"reply"}, ReadOnly...) }

// annotate adds the standard MCP tool hints: everything PeerChirp does stays on
// this computer (not open-world), and nothing deletes data.
func annotate(t tool) tool {
	a := map[string]any{"openWorldHint": false, "destructiveHint": false}
	for _, n := range ReadOnly {
		if n == t.Name {
			a["readOnlyHint"] = true
		}
	}
	if t.Name == "get_session_history" {
		a["readOnlyHint"] = true
	}
	t.Annotations = a
	return t
}

func obj(props map[string]any, required ...string) map[string]any {
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func str(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
func num(desc string) map[string]any { return map[string]any{"type": "integer", "description": desc} }
func boolean(desc string) map[string]any {
	return map[string]any{"type": "boolean", "description": desc}
}

var tools = []tool{
	{Name: "whoami", method: "whoami", Description: "Return your own PeerChirp session identity, as established by your runtime.", InputSchema: obj(map[string]any{})},
	{Name: "list_agents", method: "list_agents", Description: "List AI agent installations PeerChirp can reach (Claude Code, Codex, …) and whether they are installed.", InputSchema: obj(map[string]any{})},
	{Name: "get_agent_capabilities", method: "get_agent_capabilities", Description: "Show which communication capabilities an agent supports on this machine (verified, experimental, unsupported) and the options allowed for new sessions (models, efforts, modes).",
		InputSchema: obj(map[string]any{"agent": str("Provider name, e.g. claude or codex.")}, "agent")},
	{Name: "list_sessions", method: "list_sessions", Description: "List running, idle and historical sessions of one or all agents on this computer, newest first.",
		InputSchema: obj(map[string]any{
			"agent": str("Optional provider filter, e.g. codex."),
			"query": str("Optional text matched against titles, previews and directories."),
			"state": str("Optional state filter: running, idle, dormant, waiting_for_approval."),
			"cwd":   str("Optional exact working directory filter."),
			"limit": num("Maximum sessions to return (default 20, max 200)."),
		})},
	{Name: "search_sessions", method: "search_sessions", Description: "Search session titles, first prompts and directories across agents.",
		InputSchema: obj(map[string]any{"query": str("Text to search for."), "agent": str("Optional provider filter."), "limit": num("Maximum results.")}, "query")},
	{Name: "get_session", method: "get_session", Description: "Get metadata and the current state of one session, and how a person opens it in its agent's terminal and desktop app (open).",
		InputSchema: obj(map[string]any{"session_id": str("Universal session id, \"<provider>:<native id>\".")}, "session_id")},
	{Name: "get_session_history", method: "get_session_history", Description: "Read a page of a session's native conversation (newest page first; pass next_cursor to go further back).",
		InputSchema: obj(map[string]any{"session_id": str("Universal session id."), "cursor": str("Cursor from a previous page."), "limit": num("Items per page.")}, "session_id")},
	{Name: "send_message", method: "send_message", Description: "Send a message to another agent session. Use to: \"<provider>:<session id>\" for an existing session (running, idle or historical; dormant sessions are resumed natively), to: \"<provider>\" with folder: \"<path>\" for that agent's session working in a folder, or to: \"<provider>:new\" to create a new session. Returns immediately with a message id; delivery continues in the background. Do not wait for the reply: keep working, it reaches your session on its own.",
		InputSchema: obj(map[string]any{
			"to":                 str("Destination: \"<provider>:<native session id>\", \"<provider>:new\", or just \"<provider>\" (claude, codex, hermes, antigravity) together with folder."),
			"folder":             str("With to naming an agent only: send to that agent's most recently active session working in this folder, without looking it up first."),
			"message":            str("Natural-language message."),
			"payload":            map[string]any{"type": "object", "description": "Optional structured data sent with the message."},
			"conversation_id":    str("Optional: continue an existing conversation you take part in."),
			"idempotency_key":    str("Optional key; sending again with the same key does not deliver twice."),
			"expires_in_seconds": num("Optional: give up if not delivered within this many seconds."),
			"delivery": obj(map[string]any{
				"mode": map[string]any{"type": "string", "enum": []string{"auto", "queue", "steer"}, "description": "auto (default): deliver as soon as a supported mechanism allows, resuming dormant sessions; queue: only deliver at the recipient's next turn, never wake it; steer: inject into an active turn where supported and allowed by the user."},
				"wake": boolean("Set false to never resume a dormant recipient for this message."),
			}),
			"new_session": obj(map[string]any{
				"model":     str("Model, when creating a session (see get_agent_capabilities). Omit for the native default."),
				"effort":    str("Reasoning effort, when supported."),
				"workspace": str("Working directory for the new session (an existing folder). Defaults to yours."),
				"mode":      str("Execution or permission mode allowed by the user (e.g. Claude plan/acceptEdits, Codex read-only/workspace-write)."),
				"title":     str("Optional session title."),
				"options":   map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "Agent-specific options listed by get_agent_capabilities (e.g. Hermes provider)."},
			}),
		}, "to", "message")},
	{Name: "reply", method: "reply", Description: "Reply to a message you received; the reply goes back to the exact session that sent it (resuming it if it has closed).",
		InputSchema: obj(map[string]any{
			"message_id":      str("The id of the message you are answering (from the <peerchirp-message> block or your inbox)."),
			"message":         str("Your reply: an acknowledgement, a question, or results."),
			"payload":         map[string]any{"type": "object", "description": "Optional structured data."},
			"idempotency_key": str("Optional key to make retries safe."),
		}, "message_id", "message")},
	{Name: "get_inbox", method: "get_inbox", Description: "Retrieve messages sent to your session.",
		InputSchema: obj(map[string]any{"unread_only": boolean("Only unread messages (default true)."), "limit": num("Maximum messages (default 20)."), "since_hours": num("Only messages from the last N hours."), "mark_read": boolean("Mark returned messages as read (default true).")})},
	{Name: "get_message_status", method: "get_message_status", Description: "Show a message's delivery state, execution state and audit trail.",
		InputSchema: obj(map[string]any{"message_id": str("Message id.")}, "message_id")},
	{Name: "get_conversation", method: "get_conversation", Description: "Retrieve the whole cross-agent thread a message belongs to.",
		InputSchema: obj(map[string]any{"conversation_id": str("Conversation id.")}, "conversation_id")},
	{Name: "wait_for_messages", method: "wait_for_messages", Description: "Block (bounded, cancellable) until a new message addressed to you arrives. Use only when the user explicitly asks you to wait: replies reach your session on their own, so normally keep working instead.",
		InputSchema: obj(map[string]any{"timeout_seconds": num("How long to wait, up to the user's maximum (default and max 600).")})},
	{Name: "cancel_message", method: "cancel_message", Description: "Cancel a message you sent that has not been delivered yet.",
		InputSchema: obj(map[string]any{"message_id": str("Message id.")}, "message_id")},
}

// Tools returns the MCP tool definitions.
func Tools() []tool {
	out := make([]tool, len(tools))
	for i, t := range tools {
		out[i] = annotate(t)
	}
	return out
}

func toolByName(name string) (tool, bool) {
	for _, t := range tools {
		if t.Name == name {
			return t, true
		}
	}
	return tool{}, false
}
