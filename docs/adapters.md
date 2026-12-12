# Writing an adapter

An adapter connects PeerChirp to one agent. It lives in
`internal/adapter/<agent>/` and implements `adapter.Adapter`
([`internal/adapter/adapter.go`](../internal/adapter/adapter.go)). The daemon
owns routing, retries, limits, identity and policy. The adapter only answers
questions about the agent and runs one turn when asked.

## The contract

```go
type Adapter interface {
    Name() string
    Detect(ctx context.Context, cfg config.Config) Report
    ListSessions(ctx context.Context, f ListFilter) ([]protocol.SessionInfo, error)
    GetSession(ctx context.Context, nativeID string) (protocol.SessionInfo, error)
    History(ctx context.Context, nativeID, cursor string, limit int) (protocol.History, error)
    LiveState(ctx context.Context, nativeID string) (protocol.SessionState, string, int, error)
    ValidateNew(ctx context.Context, spec *protocol.NewSessionSpec, policy config.Provider) error
    RunTurn(ctx context.Context, req TurnRequest, obs TurnObserver) TurnResult
    Contains(ctx context.Context, nativeID, marker string) (bool, error)
}
```

| Method | What it must do |
|---|---|
| `Detect` | Find the CLI or app (honor `providers.<agent>.command`), report its version, label each capability honestly (see [capabilities.md](capabilities.md)), list the new-session options it accepts, and add notes on anything a user must know. |
| `ListSessions`, `GetSession` | Read sessions from the agent's own store or API. Fill `Cwd` whenever the agent records it, because users can limit PeerChirp to some folders. Return the newest sessions first and stop at `Limit`: a machine can hold thousands. Never return sessions the agent does not have. |
| `History` | Page through a session's conversation, newest first. |
| `LiveState` | Report what the agent itself shows: running, idle, dormant, deleted or unknown, with a short description of the evidence. Say `unknown` rather than guess. |
| `ValidateNew` | Reject unknown models, efforts, modes and options with `invalid_option`, and anything that widens permissions with `unauthorized`. Reject options the agent would silently ignore. Clear `spec.Workspace` when the agent starts sessions with no folder, so PeerChirp does not record one. |
| `RunTurn` | Run exactly one native turn in a new or existing session with `req.Prompt`. Call `obs.Session` as soon as a new session's id is known and `obs.Delivered` once there is evidence the agent accepted the prompt. Return `Uncertain` when you cannot tell. Count approvals nobody could answer in `ApprovalsDenied`. |
| `Contains` | Report whether the session's native history contains a marker string. Reconciliation depends on this being exact. |

Three optional interfaces add to that:

| Interface | When to implement it |
|---|---|
| `adapter.Steerer` | The adapter can inject a message into a turn it is running itself. |
| `adapter.Waker` | The agent can start a turn in a session a person has open and idle, such as `codex queue` or Antigravity's `agentapi send-message`. The daemon uses it when the session's hooks report it open and idle, and when `RunTurn` fails with `adapter.ErrOpenElsewhere` (another of the agent's windows has the session open). |
| `adapter.Doorbell` | The agent shows the waker's text as the person's own message (Codex). The daemon then wakes the window with a one-line notice, and the message reaches the session through its hooks or its inbox. |
| `adapter.TurnReporter` | The agent reports how a session's newest turn went (Codex's `thread/turns/list`). After a doorbell, a turn that failed fails the message and tells its sender. |
| `adapter.Projectless` | The agent's desktop app keeps chats with no project in a folder of its own (Codex's `Documents/Codex`). A new session whose sender has no real folder starts there. |
| `adapter.AppAdder` | The agent's desktop app leaves some sessions out but can add one by id (the Claude desktop app and `claude -p` sessions). For sessions PeerChirp created, after a turn, until `InApp` confirms it (three tries at most), unless `show_in_app` is off. |
| `adapter.Opener` | Says how a person opens a session in the agent's terminal and app, for `get_session`'s `open` field. |
| `adapter.PartialWaker` | The waker reaches only some sessions (the Antigravity app's conversations, not the CLI's). The daemon does not try the others. |
| `adapter.Availability` | Some of the agent's sessions take messages only while an app runs, as the Antigravity app's conversations do. While `Available(ctx, nativeID)` reports false for a destination (an empty id means a new session), the daemon keeps the message waiting, without using up attempts, and says what it waits for. |

## Rules

1. **Use the agent's native interfaces.** Resume with the agent's own resume
   command or API, never by replaying a transcript into a new session.
2. **Never widen permissions.** Pass an explicit, non-bypassing permission or
   sandbox mode on every turn. Refuse modes that disable approvals. When a turn
   asks a person for approval, deny it or leave it waiting. Never approve.
3. **Never pass user-controlled text as a flag.** Session ids are validated by
   `protocol.ValidateNativeID`. Pass prompts on stdin or as a single argument
   value. Never build a shell command line.
4. **Prove delivery.** `Delivered` needs evidence from the agent (an event, a
   history entry), not just a started process.
5. **Pass identity through.** Put `req.LaunchToken` and `req.PeerChirpHome` into
   the agent process's environment, so the PeerChirp plugin's tools inside the
   session know which session they serve.
6. **Label only what you tested.** New capabilities start as `experimental`
   and become `verified` only after a live test, recorded in
   [testing.md](testing.md).

## Registering

Add the adapter to `registry()` in `cmd/peerchirp/main.go`, a default policy in
`config.Default()`, and, if the agent has a plugin system, a plugin in
`internal/plugin` with its installer in `internal/install` (install through
the agent's own plugin command). Hook events must be mapped to PeerChirp's
events in `hooks.Canonical`. Regenerate the repository's copy of the plugins
with `go run ./cmd/peerchirp plugin export .`; a test fails when it is stale.
