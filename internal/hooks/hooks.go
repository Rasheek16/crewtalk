// Package hooks implements `peerchirp hook <provider> <event>`, the command
// Claude Code and Codex run at lifecycle points. It reports the session's
// state to the daemon and, when messages are waiting, injects them into the
// running session through the hook's documented output fields. It always
// exits successfully so it can never break the agent.
package hooks

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/Rasheek16/peerchirp/internal/adapter/antigravity"
	"github.com/Rasheek16/peerchirp/internal/adapter/claude"
	"github.com/Rasheek16/peerchirp/internal/client"
	"github.com/Rasheek16/peerchirp/internal/config"
	"github.com/Rasheek16/peerchirp/internal/daemon"
	"github.com/Rasheek16/peerchirp/internal/guide"
	"github.com/Rasheek16/peerchirp/internal/protocol"
	"github.com/Rasheek16/peerchirp/internal/sysx"
)

type input struct {
	SessionID      string `json:"session_id"`
	Cwd            string `json:"cwd"`
	HookEventName  string `json:"hook_event_name"`
	StopHookActive bool   `json:"stop_hook_active"`
	TranscriptPath string `json:"transcript_path"`
	// Antigravity's hook payloads are camelCase and name the session a
	// conversation.
	ConversationID string   `json:"conversationId"`
	EventName      string   `json:"hookEventName"`
	WorkspacePaths []string `json:"workspacePaths"`
	InvocationNum  int      `json:"invocationNum"`
}

// normalize maps an Antigravity payload onto the fields the other agents use.
// Its hooks run in the plugin's folder, so the working directory is the
// conversation's own (cwd, else its first workspace) or none.
func (in *input) normalize(provider string) {
	if provider != "antigravity" {
		return
	}
	in.SessionID, in.HookEventName = in.ConversationID, in.EventName
	if in.Cwd == "" && len(in.WorkspacePaths) > 0 {
		in.Cwd = in.WorkspacePaths[0]
	}
	if in.HookEventName == "PreInvocation" {
		// PreInvocation runs before every model call: the first starts the
		// turn, the later ones follow tool results.
		in.HookEventName = "UserPromptSubmit"
		if in.InvocationNum > 0 {
			in.HookEventName = "PostToolUse"
		}
	}
}

// countingWriter remembers whether anything was written.
type countingWriter struct {
	w io.Writer
	n int
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += n
	return n, err
}

// Run executes a hook. stdin carries the agent's hook payload.
func Run(provider, event string, stdin io.Reader, stdout io.Writer) {
	if provider == "antigravity" {
		// Antigravity parses hook output strictly as JSON: answer with an
		// empty object when there is nothing to add.
		cw := &countingWriter{w: stdout}
		defer func() {
			if cw.n == 0 {
				fmt.Fprintln(cw.w, "{}")
			}
		}()
		stdout = cw
	}
	defer func() { _ = recover() }()
	started := time.Now()
	// Decode only the fields PeerChirp needs, then drain the rest: Hermes sends
	// the whole conversation with some events and must never block on a
	// closed pipe.
	var in input
	_ = json.NewDecoder(stdin).Decode(&in)
	_, _ = io.Copy(io.Discard, stdin)
	in.normalize(provider)
	if in.HookEventName != "" {
		event = in.HookEventName
	}
	event = Canonical(provider, event)
	if in.SessionID == "" {
		return
	}
	if in.Cwd == "" && provider != "antigravity" {
		in.Cwd, _ = os.Getwd()
	}
	cfg, err := config.Load()
	if err != nil || !cfg.InWorkspace(in.Cwd) {
		return // outside the workspaces limit: do nothing, start nothing
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := client.Connect(ctx, event == "SessionStart" || event == "Register")
	if err != nil {
		return
	}
	ev := daemon.HookEvent{Provider: provider, Event: event, SessionID: in.SessionID, Cwd: in.Cwd, StopHookActive: in.StopHookActive, At: started.UnixMilli()}
	if event == "Stop" && provider == "claude" && attended() && claude.SessionSupportsWake(ctx, in.TranscriptPath) {
		// The background wait hook delivers anything that arrives now, as
		// a wake-up. Blocking the stop would show the person a "Stop hook
		// reported a problem" message with the whole envelope.
		ev.NoPickup = true
	}
	if event == "Stop" && provider == "hermes" {
		// Hermes takes a message only at the start of a turn (pre_llm_call);
		// the plugin's wait thread delivers one that arrives while idle.
		ev.NoPickup = true
	}
	if event == "Stop" && provider == "antigravity" {
		// In the app, PeerChirp hands a message that arrives as the turn ends
		// to the idle conversation with agentapi send-message, as a turn of
		// its own. Nothing reaches an idle agy window from outside, so there
		// the end of the turn takes it.
		ev.NoPickup = !antigravity.IsCLI(in.SessionID)
	}
	if a, ok := client.AgentAncestor(); ok && a.Provider() == provider {
		ev.AgentPID = a.PID()
	}
	var reply daemon.HookReply
	if err := c.Call(ctx, "hook_event", ev, protocol.Caller{Provider: provider, Session: in.SessionID, Source: "hook"}, &reply); err != nil {
		return
	}
	pickup := reply.Inject != "" && reply.ClaimToken != ""
	text := ""
	if pickup {
		text = reply.Inject
	}
	if event == "SessionStart" && provider != "hermes" && provider != "antigravity" {
		// Tell the session when to use PeerChirp, so the user never has to.
		// SessionStart also fires after a resume or a compaction, which
		// keeps the note in context. (Hermes carries the note in PeerChirp's
		// tool descriptions, Antigravity in the plugin's rules.)
		text = strings.TrimSpace(guide.SessionStart + "\n\n" + text)
	}
	if text == "" {
		return
	}
	out := OutputFor(provider, event, text)
	if out == nil {
		return
	}
	b, _ := json.Marshal(out)
	if _, err := fmt.Fprintln(stdout, string(b)); err != nil {
		return
	}
	if f, ok := stdout.(*os.File); ok {
		_ = f.Sync()
	}
	if pickup {
		_ = c.Call(ctx, "ack_pickup", map[string]string{"claim_token": reply.ClaimToken, "via": provider + ":" + event}, protocol.Caller{Source: "hook"}, nil)
	}
}

// WaitEvent is the hook event name of the background wait hook.
const WaitEvent = "Wait"

// WaitHours bounds how long one wait hook stays in the background.
const WaitHours = 8

// Wait runs in the background while a session a person has open is idle. It
// waits for a PeerChirp message addressed to the session and hands it over,
// which wakes the session with it:
//
//   - Claude Code runs it after each turn as an asyncRewake hook: the message
//     goes to stderr and Wait exits with code 2.
//   - The Hermes plugin runs it from a background thread of an interactive
//     Hermes window: the message goes to stdout as {"inject": "..."} and Wait
//     exits 0; the plugin passes it to Hermes' inject_message.
//
// It exits 0 without output when there is nothing to do (the person started a
// turn, the window closed, PeerChirp is driving the session), and never starts
// the daemon.
func Wait(provider string, stdin io.Reader, stdout, stderr io.Writer) int {
	code := 0
	func() {
		defer func() { _ = recover() }()
		var in input
		_ = json.NewDecoder(stdin).Decode(&in)
		_, _ = io.Copy(io.Discard, stdin)
		if in.SessionID == "" {
			return
		}
		// Hermes runs Wait only from an interactive window (the plugin checks);
		// Claude Code marks unattended runs itself.
		if provider == "claude" && !attended() {
			return
		}
		if provider == "claude" && !claude.SessionSupportsWake(context.Background(), in.TranscriptPath) {
			return
		}
		if in.Cwd == "" {
			in.Cwd, _ = os.Getwd()
		}
		if cfg, err := config.Load(); err != nil || !cfg.InWorkspace(in.Cwd) {
			return
		}
		ev := daemon.IdleWait{Provider: provider, SessionID: in.SessionID, Cwd: in.Cwd, MaxSeconds: 600}
		a, ok := client.AgentAncestor()
		if !ok || a.Provider() != provider {
			// Without the agent's process there is no telling when its
			// window closes; a message taken now could be lost.
			return
		}
		ev.AgentPID = a.PID()
		caller := protocol.Caller{Provider: provider, Session: in.SessionID, Source: "hook"}
		deadline := time.Now().Add(WaitHours * time.Hour)
		for time.Now().Before(deadline) && sysx.Alive(ev.AgentPID) {
			ctx, cancel := context.WithTimeout(context.Background(), 11*time.Minute)
			c, err := client.Connect(ctx, false)
			if err != nil {
				cancel()
				time.Sleep(30 * time.Second) // the daemon may be restarting
				continue
			}
			var r daemon.IdleReply
			err = c.Call(ctx, "idle_wait", ev, caller, &r)
			cancel()
			if err != nil {
				time.Sleep(15 * time.Second)
				continue
			}
			if r.Done {
				return
			}
			if r.Inject == "" || r.ClaimToken == "" {
				continue
			}
			if !sysx.Alive(ev.AgentPID) {
				// The window closed: leave the claim unconfirmed, so it
				// expires and PeerChirp resumes the session instead.
				return
			}
			out, text := stderr, r.Inject
			if provider == "hermes" {
				b, _ := json.Marshal(map[string]string{"inject": r.Inject})
				out, text = stdout, string(b)
			}
			if _, err := fmt.Fprintln(out, text); err != nil {
				return // the claim expires and the message is delivered later
			}
			if f, ok := out.(*os.File); ok {
				_ = f.Sync()
			}
			actx, acancel := context.WithTimeout(context.Background(), 10*time.Second)
			if ac, err := client.Connect(actx, false); err == nil {
				_ = ac.Call(actx, "ack_pickup", map[string]string{"claim_token": r.ClaimToken, "via": provider + ":" + WaitEvent}, protocol.Caller{Source: "hook"}, nil)
			}
			acancel()
			if provider != "hermes" {
				code = 2 // Claude Code's asyncRewake wakes the session on exit code 2
			}
			return
		}
	}()
	return code
}

// attended reports whether a person is at the session. Claude Code marks
// sessions run with -p (and the SDK) as unattended; it waits for background
// hooks before such a run exits, so waiting there would hold the run open.
func attended() bool {
	if v := os.Getenv("CLAUDE_CODE_SESSION_ATTENDED"); v != "" {
		return v != "0"
	}
	ep := os.Getenv("CLAUDE_CODE_ENTRYPOINT")
	return ep != "" && !strings.HasPrefix(ep, "sdk")
}

// Canonical maps an agent's own hook event names onto PeerChirp's.
func Canonical(provider, event string) string {
	if provider == "hermes" {
		switch event {
		case "on_session_start":
			return "Register"
		case "pre_llm_call":
			return "UserPromptSubmit"
		case "on_session_end":
			// Hermes fires on_session_end at the end of every turn
			// (run_conversation), not when the window closes.
			return "Stop"
		case "on_session_finalize":
			// The real end: the window exits, or /new or /reset.
			return "SessionEnd"
		}
	}
	return event
}

// OutputFor builds the hook output for a provider.
func OutputFor(provider, event, text string) map[string]any {
	if provider == "antigravity" {
		// SessionStart and PreInvocation inject steps; a system message,
		// since the text is not the person's.
		switch event {
		case "SessionStart", "UserPromptSubmit", "PostToolUse":
			return map[string]any{"injectSteps": []any{map[string]any{"systemMessage": map[string]any{"systemMessage": text}}}}
		case "Stop":
			// The agent goes on with the message as a system message.
			return map[string]any{"decision": "continue", "reason": text}
		}
		return nil
	}
	if provider == "hermes" {
		// Hermes' pre_llm_call appends {"context": ...} to the user's
		// message for this turn.
		if event == "UserPromptSubmit" {
			return map[string]any{"context": text}
		}
		return nil
	}
	return Output(event, text)
}

// Output builds the documented hook output that adds text to the session.
// Stop blocks the end of the turn so the agent continues with the message;
// the other events add it as context.
func Output(event, text string) map[string]any {
	switch event {
	case "Stop", "SubagentStop":
		return map[string]any{"decision": "block", "reason": text}
	case "SessionStart", "UserPromptSubmit", "PostToolUse":
		return map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": event, "additionalContext": text}}
	}
	return nil
}
