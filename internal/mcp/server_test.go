package mcp

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Rasheek16/peerchirp/internal/protocol"
)

func TestCodexMetadataIdentity(t *testing.T) {
	meta := json.RawMessage(`{"threadId":"019b2c4e-0b31-7e8a-a4c6-2f9d18e7c350","x-codex-turn-metadata":{"thread_id":"019b2c4e-0b31-7e8a-a4c6-2f9d18e7c350"}}`)
	c := callerFor(protocol.Caller{}, meta)
	if c.Provider != "codex" || c.Session != "019b2c4e-0b31-7e8a-a4c6-2f9d18e7c350" {
		t.Fatalf("got %+v", c)
	}
	// The token is kept for the daemon, which prefers it when it belongs to
	// this agent; the thread id is the fallback when it leaked in.
	withToken := callerFor(protocol.Caller{LaunchToken: "tok"}, meta)
	if withToken.LaunchToken != "tok" || withToken.Session != "019b2c4e-0b31-7e8a-a4c6-2f9d18e7c350" {
		t.Fatalf("got %+v", withToken)
	}
	if bad := callerFor(protocol.Caller{}, json.RawMessage(`{"threadId":"--evil"}`)); bad.Session != "" {
		t.Fatal("invalid id accepted")
	}
	claude := protocol.Caller{Provider: "claude", Session: "abc"}
	if got := callerFor(claude, meta); got.Provider != "claude" {
		t.Fatal("metadata must not override a Claude identity")
	}
}

func TestInitializeAndToolsList(t *testing.T) {
	in := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/list"}
{"jsonrpc":"2.0","id":3,"method":"nope"}
`)
	var out bytes.Buffer
	if err := Serve(in, &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 responses, got %d:\n%s", len(lines), out.String())
	}
	var tl struct {
		Result struct {
			Tools []struct{ Name string } `json:"tools"`
		} `json:"result"`
	}
	json.Unmarshal([]byte(lines[1]), &tl)
	names := map[string]bool{}
	for _, tool := range tl.Result.Tools {
		names[tool.Name] = true
	}
	for _, want := range []string{"whoami", "list_agents", "get_agent_capabilities", "list_sessions", "search_sessions", "get_session", "get_session_history", "send_message", "reply", "get_inbox", "get_message_status", "get_conversation", "wait_for_messages"} {
		if !names[want] {
			t.Errorf("missing tool %s", want)
		}
	}
	if !strings.Contains(lines[2], "-32601") {
		t.Errorf("unknown method not rejected: %s", lines[2])
	}
}

func TestAntigravityMetadataIdentity(t *testing.T) {
	meta := json.RawMessage(`{"antigravity.google/conversation_id":"873bdb0b-747d-41bb-a40d-5677997cc3a6","antigravity.google/root_conversation_id":"873bdb0b-747d-41bb-a40d-5677997cc3a6","progressToken":"x"}`)
	base := protocol.Caller{Provider: "antigravity", AncestorProvider: "antigravity", Cwd: "/home/a/.gemini/config/plugins/peerchirp"}
	if c := callerFor(base, meta); c.Provider != "antigravity" || c.Session != "873bdb0b-747d-41bb-a40d-5677997cc3a6" || c.AgentPID != 0 || c.Cwd != "" {
		t.Fatalf("got %+v", c)
	}
	// Under another agent's process the metadata says nothing about the caller.
	if c := callerFor(protocol.Caller{AncestorProvider: "claude"}, meta); c.Session != "" {
		t.Fatalf("accepted under claude: %+v", c)
	}
	if c := callerFor(protocol.Caller{Provider: "codex", Session: "t1"}, meta); c.Provider != "codex" {
		t.Fatal("metadata must not override a Codex identity")
	}
	if c := callerFor(base, json.RawMessage(`{"antigravity.google/conversation_id":"../x"}`)); c.Session != "" {
		t.Fatal("invalid id accepted")
	}
}
