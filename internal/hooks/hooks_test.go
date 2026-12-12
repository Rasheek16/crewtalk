package hooks

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Rasheek16/peerchirp/internal/plugin"
)

func TestOutputShapes(t *testing.T) {
	stop := Output("Stop", "msg")
	if stop["decision"] != "block" || stop["reason"] != "msg" {
		t.Fatalf("Stop output wrong: %v", stop)
	}
	ptu := Output("PostToolUse", "msg")
	hso, _ := ptu["hookSpecificOutput"].(map[string]any)
	if hso["hookEventName"] != "PostToolUse" || hso["additionalContext"] != "msg" {
		t.Fatalf("PostToolUse output wrong: %v", ptu)
	}
	if Output("SessionEnd", "msg") != nil {
		t.Fatal("SessionEnd cannot inject")
	}
}

func TestHermesMapping(t *testing.T) {
	if Canonical("hermes", "pre_llm_call") != "UserPromptSubmit" || Canonical("hermes", "on_session_start") != "Register" || Canonical("claude", "Stop") != "Stop" {
		t.Fatal("event mapping wrong")
	}
	// Hermes fires on_session_end after every turn; treating it as the end of
	// the session marked open windows dormant after each turn.
	if Canonical("hermes", "on_session_end") != "Stop" || Canonical("hermes", "on_session_finalize") != "SessionEnd" {
		t.Fatalf("hermes end events: %s, %s", Canonical("hermes", "on_session_end"), Canonical("hermes", "on_session_finalize"))
	}
	if OutputFor("hermes", "Stop", "m") != nil {
		t.Fatal("Hermes cannot take a message at the end of a turn")
	}
	out := OutputFor("hermes", "UserPromptSubmit", "m")
	if out["context"] != "m" || OutputFor("hermes", "Register", "m") != nil {
		t.Fatalf("hermes output wrong: %v", out)
	}
}

func TestWaitMatchesThePlugin(t *testing.T) {
	if WaitEvent != plugin.WaitEvent || WaitHours*60*60 != plugin.WaitSeconds {
		t.Fatalf("hooks and plugin disagree on the wait hook: %s/%d vs %s/%d", WaitEvent, WaitHours*3600, plugin.WaitEvent, plugin.WaitSeconds)
	}
}

// The Hermes plugin runs Wait only from an interactive window; run from
// anywhere else (no Hermes process above it) it must return at once, or the
// plugin's background thread would hold a claim nobody can deliver.
func TestHermesWaitNeedsAHermesProcess(t *testing.T) {
	t.Setenv("PEERCHIRP_HOME", t.TempDir())
	var out, errOut strings.Builder
	start := time.Now()
	code := Wait("hermes", strings.NewReader(`{"session_id":"20261210_120000_abcdef","cwd":"."}`), &out, &errOut)
	if code != 0 || out.Len()+errOut.Len() != 0 || time.Since(start) > 5*time.Second {
		t.Fatalf("without a Hermes process: code %d, output %q %q, %s", code, out.String(), errOut.String(), time.Since(start))
	}
}

func TestWaitDoesNothingUnattended(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ATTENDED", "0")
	var out, errOut strings.Builder
	start := time.Now()
	code := Wait("claude", strings.NewReader(`{"session_id":"abc","cwd":"."}`), &out, &errOut)
	if code != 0 || out.Len()+errOut.Len() != 0 || time.Since(start) > 5*time.Second {
		t.Fatalf("an unattended session must return at once: code %d, output %q %q", code, out.String(), errOut.String())
	}
	t.Setenv("CLAUDE_CODE_SESSION_ATTENDED", "")
	t.Setenv("CLAUDE_CODE_ENTRYPOINT", "sdk-cli")
	if attended() {
		t.Fatalf("an sdk entrypoint is unattended")
	}
	t.Setenv("CLAUDE_CODE_ENTRYPOINT", "cli")
	if !attended() {
		t.Fatalf("the cli entrypoint is attended")
	}
}

func TestAntigravityPayloads(t *testing.T) {
	cases := []struct {
		raw, event, cwd string
	}{
		{`{"conversationId":"c1","hookEventName":"SessionStart","cwd":"","workspacePaths":[]}`, "SessionStart", ""},
		{`{"conversationId":"c1","hookEventName":"PreInvocation","invocationNum":0,"workspacePaths":["/w"]}`, "UserPromptSubmit", "/w"},
		{`{"conversationId":"c1","hookEventName":"PreInvocation","invocationNum":3,"cwd":"/x","workspacePaths":["/w"]}`, "PostToolUse", "/x"},
		{`{"conversationId":"c1","hookEventName":"Stop","terminationReason":"NO_TOOL_CALL"}`, "Stop", ""},
	}
	for _, c := range cases {
		var in input
		if err := json.Unmarshal([]byte(c.raw), &in); err != nil {
			t.Fatal(err)
		}
		in.normalize("antigravity")
		if in.SessionID != "c1" || in.HookEventName != c.event || in.Cwd != c.cwd {
			t.Fatalf("%s: got session %q event %q cwd %q", c.raw, in.SessionID, in.HookEventName, in.Cwd)
		}
	}
	// Other agents' payloads are left as they are.
	in := input{SessionID: "s", HookEventName: "Stop", ConversationID: "c1", EventName: "PreInvocation"}
	in.normalize("claude")
	if in.SessionID != "s" || in.HookEventName != "Stop" {
		t.Fatalf("claude payload changed: %+v", in)
	}
}

func TestAntigravityOutput(t *testing.T) {
	out := OutputFor("antigravity", "PostToolUse", "msg")
	b, _ := json.Marshal(out)
	if string(b) != `{"injectSteps":[{"systemMessage":{"systemMessage":"msg"}}]}` {
		t.Fatalf("got %s", b)
	}
	// Only an agy window picks a message up at Stop (the app's conversations
	// are woken with agentapi instead): the agent goes on with it.
	b, _ = json.Marshal(OutputFor("antigravity", "Stop", "msg"))
	if string(b) != `{"decision":"continue","reason":"msg"}` {
		t.Fatalf("Stop got %s", b)
	}
	// Antigravity parses hook output strictly: a hook with nothing to add
	// answers {} (here: no session in the payload).
	var buf bytes.Buffer
	Run("antigravity", "PreInvocation", strings.NewReader(`{"hookEventName":"PreInvocation"}`), &buf)
	if strings.TrimSpace(buf.String()) != "{}" {
		t.Fatalf("got %q", buf.String())
	}
	buf.Reset()
	Run("claude", "Stop", strings.NewReader(`{}`), &buf)
	if buf.Len() != 0 {
		t.Fatalf("claude got %q", buf.String())
	}
}
