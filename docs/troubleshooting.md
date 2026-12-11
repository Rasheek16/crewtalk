# Troubleshooting

Start with:

```
crewtalk doctor
crewtalk messages show <message id>    # every delivery event for one message
crewtalk logs                          # the daemon log
```

`messages show` usually tells you what is wrong: each attempt, what Crewtalk
waited for, and the agent's own error.

## The agent does not use Crewtalk when asked

Check that the plugin is installed and enabled (`crewtalk doctor`, or the
agent's own `claude plugin list`, `codex plugin list`, `hermes plugins
list`), and restart the session: plugins load when a session starts. Ask
in plain terms ("ask Codex …", "get a second opinion from Claude …"); the
plugin's skill and session note tell the agent to use Crewtalk for that. In
`claude -p`, Crewtalk's tools need permission like any other tool (for
example `--allowedTools mcp__plugin_crewtalk_crewtalk`).

## A message stays `queued`

Read `waiting_for` in `crewtalk messages show <id>`.

- **"the open session's next hook delivery point"**: the recipient is open
  and busy, or open in an agent Crewtalk cannot wake. Crewtalk delivers into
  open sessions through hooks, at the session's next tool call, turn end or
  prompt. Idle sessions in Claude Code 2.1.337 or later, and in Codex, are
  woken instead. Otherwise the message waits until someone uses the session
  or it closes, and then Crewtalk resumes it. If the plugin is not installed,
  run `crewtalk install <agent>` and restart the session. Codex runs the
  plugin's hooks only when they are trusted, which setup does for you.
- **"the window's next turn: Crewtalk queued a one-line notice there"**: the
  recipient is a Codex chat open in a Codex window, such as the desktop app.
  Codex shows queued text as your own message, so Crewtalk queued a short
  notice (`[Crewtalk] New message from ...`) rather than the message. The
  turn it starts takes the message through Crewtalk's hooks, or Codex reads
  it with `get_inbox`. A thread whose last turn you interrupted holds its
  queue until its next turn ends. In the desktop app, check that Crewtalk's
  hooks are trusted (Settings > Hooks), and restart the app after `crewtalk
  setup` so open chats load them.
- **"it ran the turn Crewtalk's notice started without reading the
  message"**: the Codex chat ran its turn, but Crewtalk's hooks did not run
  there and Codex did not read its inbox. Restart the Codex desktop app so
  the chat loads the hooks, or ask Codex in that chat to check its Crewtalk
  inbox.
- **"could not run the turn Crewtalk's notice started"**: the message
  failed because Codex refused to run a turn in that chat, for the reason
  that follows. "The '<model>' model is not supported" means the chat is
  set to a model Codex no longer offers: pick another model in that chat,
  then send the message again.
- **You cannot find a session Crewtalk started**: see "Finding a session
  Crewtalk started" in [install.md](install.md). The Codex app shows a
  session only under one of your projects or under Chats, and `codex
  resume` lists only the current folder's sessions without `--all`.
- **An open Antigravity CLI (`agy`) window** takes the message when its next
  turn starts or ends. An idle `agy` window gets it when you next send it
  something; close the window and Crewtalk runs the turn without one.
- **"Antigravity to start"**: the recipient is a conversation of the
  Antigravity desktop app, and the app is not running. The message goes out
  once it runs. `crewtalk doctor` shows Antigravity as "not running now"
  then. Conversations started in `agy` do not wait for the app.
- **A busy Antigravity conversation** gets the message before its next model
  call. If it is waiting for you to allow a step in the app, the message
  waits too.
- **"the recipient's next turn (sender asked Crewtalk not to wake it)"**: it
  was sent with `queue` or `wake: false`.
- **"automatic wake-up is disabled"**: `auto_wake` is off in your
  configuration.

## `identity_required`

Crewtalk could not tell which session is calling. Check `crewtalk doctor`:

- The agent's plugin line should show `[ok]`. If it doesn't, run `crewtalk
  install <agent>` and restart the session.
- **Codex:** if `crewtalk doctor` says Crewtalk hooks await review, run
  `crewtalk setup`; until they are trusted, Codex sessions identify
  themselves only while they call Crewtalk's tools.
- Run `crewtalk mcp --whoami` from the same terminal to see what Crewtalk detects.

## `session_not_found` for a session that exists

Check the id with `crewtalk sessions` (it lists the most recent sessions; agents
can also search). If you limited Crewtalk with `workspaces` in
`~/.crewtalk/config.json`, the session's working directory is outside those
folders: add the folder or remove the limit. Hermes does not record working
directories, so with a limit set, a Hermes session is visible only once
Crewtalk created it, or once it called Crewtalk from a listed folder.
Antigravity conversations outside an Antigravity project have no folder, so
with a limit set they are not reachable.

## Antigravity asks before every Crewtalk tool call

Setup allows Crewtalk's `reply` and read-only tools in Antigravity. If it
still asks, run `crewtalk doctor`: it warns when those entries are missing
from `~/.gemini/config/config.json`, and `crewtalk install antigravity` adds
them back. `send_message` asks by design.

## `provider_unavailable`

The agent was not found: not on the daemon's `PATH`, nor in the places
Crewtalk also looks (editor extensions, desktop apps, `~/.local/bin`; see
[install.md](install.md#where-crewtalk-looks-for-agents)). The daemon may
have been started from a different environment than your terminal. Set the
full path in `~/.crewtalk/config.json`:

```json
{ "providers": { "hermes": { "enabled": true, "command": "/path/to/hermes" } } }
```

Then run `crewtalk stop` and `crewtalk start`.

## Codex shows "Hooks need review"

Setup marks Crewtalk's hooks trusted, so Codex should not ask about them.
If it does, the hook commands changed since they were trusted (for example,
Crewtalk was moved or updated and the daemon has not checked yet): run
`crewtalk setup`, or choose "Trust all and continue". Without the hooks, a
Codex window you have open looks closed to Crewtalk: messages to it are not
delivered into the window, and Crewtalk resumes the session in a turn of its
own instead.

## An agent installed after Crewtalk has no Crewtalk tools

Crewtalk sets it up within three minutes while the daemon runs (it starts at
sign-in). `crewtalk setup --check` does it at once and says what it did. If
it says "left alone", the plugin was removed or turned off in that agent, or
with `crewtalk uninstall <agent>`: run `crewtalk setup` to add it back. If it
says "not found", see [`provider_unavailable`](#provider_unavailable).

## Codex refuses to send a Crewtalk reply

Codex's automatic approval review can refuse `reply` as sending data to an
untrusted party. The Codex plugin marks `reply` as approved; run
`crewtalk install codex` to update an older copy of the plugin, then restart
Codex.

## A Codex session fails with `model_not_found`

The default model in `~/.codex/config.toml` is not available to your account.
`crewtalk doctor` warns about this. New sessions Crewtalk starts without a model
use Codex's own default model instead, and Crewtalk tells the sender when a
turn fails. To choose, pass a model when creating sessions (`--model`, or
`new_session.model`), or change the Codex default.

## The recipient got the message but did not reply

Execution `completed` means only that the turn ended. Look at the
recipient's conversation (`get_session_history`, or open it in the agent):

- It may have declined. Agents treat peer messages as requests, not
  instructions, and may refuse risky or open-ended work.
- A tool it needed may have been denied: approvals are never granted on a
  person's behalf. `messages show` reports how many approvals were declined.
- **Hermes:** the model may not support tool calling. A model that writes
  tool calls as plain text cannot call `reply`.

Crewtalk tells the sender when a turn that had its message ends without a
reply. For a session Crewtalk ran, it sends back that session's last message.
For an open window, it says only that no answer came; when the message
arrived while the window was busy with other work, the notice says so and
that an answer may still come later.

## `loop_detected`

A conversation reached the depth limit, or one message was repeated too
often. That is deliberate. A person starts a new conversation, or raises
`limits.max_conversation_depth` if long exchanges are expected.

## Messages after a crash show `delivery_uncertain` or execution `unknown`

After a crash, Crewtalk checks the recipient's native history for the message
id before retrying. `delivered` with execution `unknown` means the message
arrived, but Crewtalk could not watch the turn. Crewtalk does not deliver it
again.

## Reset everything

```
crewtalk stop
crewtalk uninstall all
```

Then delete `~/.crewtalk`.
