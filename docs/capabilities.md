# Capability matrix

PeerChirp reports what it can do with each agent from `peerchirp agents` and from
the `get_agent_capabilities` tool. The labels there are the same as the
labels here, and they change only when a live test changes them.

## Labels

| Label | Meaning |
|---|---|
| `verified` | Passed a live test with the real agent on the release test machine. See [testing.md](testing.md). |
| `managed_sessions_only` | Works for sessions whose turns PeerChirp runs, not for sessions a person is running in a terminal. |
| `documented_fallback` | Works through a documented, weaker mechanism, described in the notes. |
| `experimental` | Implemented, but not confirmed in a live test. |
| `unsupported` | The agent offers no way to do this. PeerChirp returns an explicit error. |

## Matrix

| Capability | Claude Code | Codex | Hermes Agent | Antigravity |
|---|---|---|---|---|
| `discover_sessions`: list an agent's sessions | verified | verified | verified¹ | verified¹⁰ |
| `read_history`: read a session's conversation | verified | verified | verified | verified |
| `observe_state`: tell running, idle and closed sessions apart | verified | documented_fallback² | verified³ | verified¹⁰ |
| `create_session`: start a new session, with options | verified | verified | verified | verified¹¹ |
| `resume_session`: continue a closed session natively | verified | verified | verified | verified¹² |
| `deliver_to_running_session`: reach an open session | verified⁴ | verified⁵ | verified⁴ | verified¹³ |
| `wake_idle_session`: start a turn in an open, idle session | verified⁸ | verified⁹ | verified⁶ | verified¹⁴ |
| `steer_active_turn`: add to a turn in progress | unsupported | managed_sessions_only⁷ | unsupported | unsupported |
| `reconcile_delivery`: prove delivery after a crash | verified | verified | verified | verified |
| `caller_identity`: know which session is calling | verified | verified | verified | verified¹⁵ |

1. Hermes records no working directory. With no `workspaces` limit (the
   default) every Hermes session is listed. With a limit, a Hermes session is
   visible once PeerChirp created it, or once it started or called PeerChirp from a
   listed folder with the PeerChirp plugin installed. The Hermes tests ran with a
   limit set.
2. Codex has no live session state PeerChirp can read from outside. PeerChirp knows
   the state of turns it runs itself, and learns about sessions open in the
   Codex terminal UI from the plugin's hooks, which Codex runs only after you
   trust them. Without them, an open Codex session looks closed to PeerChirp.
3. PeerChirp knows the state of turns it runs itself. A Hermes window with the
   PeerChirp plugin reports its sessions through the plugin's hooks: open and
   idle between turns, running during a turn, and closed when it exits
   (`on_session_finalize`) or its process is gone. Without those reports,
   PeerChirp checks for other running Hermes processes and treats a session as
   possibly open for 5 minutes after its last change.
4. Through hooks. Claude Code receives messages during a turn (after a tool
   call, `PostToolUse`), at the end of a turn (`Stop`) and when its user next
   writes (`UserPromptSubmit`). Hermes receives them at the start of its next
   turn (`pre_llm_call`), through the PeerChirp plugin's in-process hook. A
   Hermes turn cannot be interrupted.
5. The Codex plugin's hooks run once Codex trusts them, which setup records
   for PeerChirp's own hooks (Codex's hook list then reports them trusted, in
   Codex CLI 0.153.3 and the Codex app's 0.173.0): live tests confirmed
   that they register the session and report its state, and that a message
   reaches an open, idle Codex window (see 9), and that a message for a
   Codex window busy with a turn is delivered into that turn after its next
   tool call (`PostToolUse`), also when PeerChirp restarted while the
   message waited. Messages to sessions whose turns PeerChirp runs were
   verified.
6. In an interactive Hermes window, the PeerChirp plugin waits in the
   background while the window is idle, and starts a turn with a message that
   arrives through Hermes's plugin interface (`inject_message`), so an
   answer appears without the person typing. A message that arrives during a
   turn is delivered at the start of the next one. One-shot `hermes chat -q`
   runs and Hermes's messaging gateway have no window to wake: PeerChirp
   resumes those sessions once they have ended.
7. PeerChirp can steer a Codex turn that PeerChirp itself started through
   `codex app-server` (`turn/steer`), when the user sets
   `providers.codex.allow_steer`. A turn a person runs in the Codex terminal
   UI cannot be steered from outside.
8. Claude Code 2.1.337 or later, in a session a person has open (not
   `claude -p`). When a turn ends, the plugin starts a background hook
   (`asyncRewake`) that waits up to 8 hours for a message. When one
   arrives, Claude Code starts a turn with it in the open window, shown as
   "Stop hook feedback". Older versions get messages at the session's next
   hook (see 4).
9. Codex shows whatever `codex queue` hands it as the person's own message,
   so PeerChirp queues a one-line notice, not the message:
   `[PeerChirp] New reply from Claude Code ("<title>")`. The turn that
   notice starts takes the message through the plugin's hooks, which add it
   as context, or the session reads it with `get_inbox`. One notice covers
   every message that arrives before its turn starts.
   - **When it rings:** the hooks report the window open and idle, or
     another Codex process has the thread open. PeerChirp sees the latter
     from `thread-writer-locks/<id>.lock` in Codex's home, by asking the
     system which process has that file open (Windows' Restart Manager,
     `lsof` elsewhere), without taking the lock.
   - **The Codex desktop app** keeps a chat it has loaded open until it
     quits. It checks the queue about every ten seconds and runs a queued
     notice when the thread is idle. A thread whose last turn was
     interrupted holds its queue until its next turn ends.
   - **When the turn fails:** PeerChirp reads the chat's newest turn
     (`thread/turns/list`). If the turn the notice started failed, as for a
     chat set to a model Codex no longer offers, the message fails and its
     sender is told why. If the turn ended without taking the message, the
     message waits for the chat's next turn.
   - **Verified:** waking a window through `codex queue`, with Codex CLI
     0.153.3, and the lock owner (the desktop app's own `codex app-server`)
     on the tester's machine. In the desktop app, a notice started a turn
     in a chat set to `gpt-5.5`, which Codex refused, and PeerChirp read
     that failed turn back; the daemon's handling of it has unit tests.
10. Antigravity runs every conversation inside its desktop app, in one
    language server. While the app runs, PeerChirp lists conversations and
    reads their run state (idle, running) through the app's local
    conversation interface; the plugin's hooks report turns as they start and
    end. While the app is closed, PeerChirp lists conversations from their
    folders under `~/.gemini/antigravity/brain` and shows them as closed.
11. Through the app's local conversation interface. A new conversation starts
    outside any Antigravity project, so it has no folder: in it, reading or
    changing files outside Antigravity's own folders waits for a person to
    allow it in the app. Options: a model (`flash_lite`, `flash`, `pro`, or a
    model name the app knows). Antigravity has no modes or reasoning effort
    PeerChirp can set. With a `workspaces` limit set, PeerChirp refuses to
    start one, because a session with no folder could not reply.
12. A closed conversation continues when a message arrives, as long as the
    app runs. While the app is closed, messages for Antigravity wait without
    failing or using up attempts, and are delivered once it starts.
13. A message for a conversation busy with a turn is handed to it before the
    turn's next model call, through the plugin's `PreInvocation` hook, and
    the conversation sees it as a system message. A turn that makes no more
    model calls gets it when it ends (see 14).
14. PeerChirp hands the message to the app's own `agentapi send-message`
    command, which starts a turn in an idle conversation; Antigravity shows
    it to the model as a system message. Verified with Antigravity 2.39.0.
15. Antigravity names the calling conversation in every tool call it sends to
    the plugin's tool server (`antigravity.google/conversation_id`); the model
    cannot set it. The Antigravity CLI does the same (verified with `agy`
    1.5.29).
16. The Antigravity CLI (`agy`) keeps its conversations in
    `~/.gemini/antigravity-cli`, apart from the app's, and loads the same
    plugins and hooks. PeerChirp lists and reads them with the app's, and
    delivers to each where it lives:
    - An `agy` window holds the conversation's lock
      (`presence/<id>.lock`) while it has it open. PeerChirp then delivers
      through the hooks, when a turn starts or ends, and never runs a second
      `agy` on that conversation. An idle window takes the message when its
      person next sends one: `agy` has no way to hand an idle window a message
      from outside.
    - With no window open, PeerChirp runs the turn with `agy --conversation
      <id> --print`, whether or not the app runs.
    - A new conversation starts in the app when it runs, otherwise in `agy`.
    Verified with `agy` 1.5.29: the lock and its process, a `--print` turn on
    an existing conversation, and the conversation's identity in tool calls.
    Delivery end to end through PeerChirp is not yet verified live.

## What each agent needs

**Claude Code.** PeerChirp runs turns with `claude -p --output-format
stream-json`, and always passes an explicit `--permission-mode` (the
session's recorded mode, or `default`). With `--permission-prompts none`,
anything that would ask a person is denied, never approved. New sessions use
`--session-id` and existing ones `--resume`.

**Codex.** PeerChirp talks to `codex app-server` over JSON-RPC: `thread/list`
(including `exec` and app-server threads), `thread/start`, `thread/resume`,
`turn/start` and `turn/steer`. Every resume carries an explicit sandbox: the
mode PeerChirp recorded for the session, or the sandbox from the session's last
turn (capped at `workspace-write`), or `read-only`. `danger-full-access` is
never used.

**Hermes Agent.** PeerChirp runs `hermes chat -Q -q` (never `-z`, which skips
approvals), with `HERMES_EXEC_ASK=1` so commands Hermes considers dangerous
wait for a person. PeerChirp refuses to run Hermes when `approvals.mode` is
`off` or `HERMES_YOLO_MODE` is set in Hermes's `.env`. Hermes's own file
tools do not ask for approval. That is Hermes's design, and PeerChirp does not
change it. Hermes sessions reply through the PeerChirp plugin's native tools
(`peerchirp_reply` and the others), so the model has to make structured tool
calls: a model that writes tool calls as plain text cannot reply. Hermes needs a model with a context window of at least 64K
tokens. With Ollama, set `OLLAMA_CONTEXT_LENGTH` (for example `65536`) for
the Ollama server: setting the context in Hermes's `config.yaml` alone did
not reach Ollama in the tests, and Ollama silently cut Hermes's prompt of
about 17,000 tokens to 4,096, dropping most of the tool list.

**Google Antigravity.** The desktop app has to be running: its language
server hosts every conversation. PeerChirp finds it through the file the app
writes under `~/.gemini/antigravity/daemon` (its local port and access
token), and talks to its conversation interface on `127.0.0.1` only. To hand
a message to an existing conversation it runs the app's own `agentapi
send-message` command. The PeerChirp plugin lives in
`~/.gemini/config/plugins/peerchirp`: PeerChirp's tool server, a rule and a
skill that tell the model when to use PeerChirp, and three hooks
(`SessionStart`, `PreInvocation`, `Stop`). Antigravity asks a person before
a conversation calls a tool it has not been allowed to use, so setup allows
PeerChirp's `reply` and read-only tools in `~/.gemini/config/config.json`
(`userSettings.globalPermissionGrants.allow`, entries
`mcp(peerchirp_peerchirp/<tool>)`); `send_message` and the others still ask.
Turns PeerChirp starts in Antigravity keep the app's own approvals: anything
that needs approval waits for a person in the app, and PeerChirp's turn
timeout applies. PeerChirp finds Antigravity as the installed app
(`%LOCALAPPDATA%\Programs\antigravity` on
Windows, `/Applications/Antigravity.app` on macOS) or as the Antigravity CLI,
`agy` (on `PATH`, `%LOCALAPPDATA%\agy\bin` on Windows, `~/.local/bin`
elsewhere). The CLI needs no running app: PeerChirp runs `agy --print` for its
conversations.
