# Changelog

All notable changes are listed here. Versions follow [Semantic
Versioning](https://semver.org/). Before 1.0, minor versions may change the
protocol or configuration.

## [0.2.0] - 2026-12-12

### PeerChirp

- Crewtalk is now PeerChirp. Use `peerchirp` on Windows, Linux and macOS.
  The Go module, plugin IDs, MCP server, hooks and release archives use the
  new name.
- Existing users should run `crewtalk uninstall` first and copy any custom
  configuration before installing. PeerChirp uses `~/.peerchirp` and
  `PEERCHIRP_*` environment variables. Your old history stays in its original
  folder. See the [upgrade guide](https://github.com/Rasheek16/peerchirp/blob/main/docs/install.md#upgrading-from-crewtalk).
- [peerchirp.hoytics.com](https://peerchirp.hoytics.com/) has the install
  commands for all three platforms.

## [0.1.6] - 2026-12-11

### Fixed

- Hermes can answer messages again after its background review runs. The
  review starts a throwaway agent that overwrites `HERMES_SESSION_ID` for
  the whole Hermes process, and the Hermes plugin used that variable to
  name the caller of every tool call. After the first review, `reply`,
  `send_message` and the other tools went out under a session Hermes never
  saved, and Crewtalk answered `session_not_found`; messages still arrived,
  but Hermes could not answer them. The plugin now uses the session id
  Hermes passes with each tool call, and reads the variable only when that
  is missing. With Crewtalk set to keep agents set up, as it is by default,
  it refreshes the plugin within a few minutes; otherwise run
  `crewtalk setup hermes`.

## [0.1.5] - 2026-12-11

### Fixed

- Crewtalk works with Hermes 0.19 on Windows. That release moved Hermes'
  home from `~/.hermes` to `%LOCALAPPDATA%\hermes`, where Crewtalk
  did not look: it saw none of the sessions Hermes 0.19 records and kept
  its plugin in the old folder. Crewtalk now asks the installed Hermes
  (`hermes config path`), after `HERMES_HOME`. With Crewtalk set to keep
  agents set up, as it is by default, it puts its plugin in the new home
  within a few minutes; otherwise run `crewtalk setup hermes`. Hermes does
  not move your settings or sessions to the new folder itself.

## [0.1.4] - 2026-12-11

### Fixed

- A message whose Codex chat could not run the turn Crewtalk's notice
  started now fails, and its sender is told why. Before, it stayed queued
  until it expired and the sender heard nothing: for instance, a chat set to
  a model Codex no longer offers ("The 'gpt-5.5' model is not supported").
  Crewtalk reads the chat's newest turn after the notice. If that turn ended
  without taking the message, the message waits for the chat's next turn,
  and a later message rings a notice of its own.
- A new Codex session sent from a chat with no project folder now shows up
  in the Codex app. Before, it worked in the sender's throwaway folder,
  such as the Claude desktop app's scratch folder, and the Codex app listed
  it nowhere. It now starts in `Documents/Codex/<date>/<name>`, where the
  Codex app keeps its own chats with no project, and appears under Chats.
- The agents Crewtalk runs no longer inherit the agent session that started
  Crewtalk's daemon. The daemon starts from whichever agent needs it first,
  and it passed that session's variables on: a Claude Code session started
  for Codex from a Claude desktop chat claimed to be that desktop chat (its
  entrypoint, messaging socket and token), so the app hid it, and a Codex
  turn could run under another thread's sandbox flags. The daemon now drops
  the variables Claude Code, the Claude desktop app, Codex, Hermes and
  Antigravity set for their own sessions, and keeps the person's own setup
  (such as `CLAUDE_CONFIG_DIR`, `CODEX_HOME` and API keys).

### Added

- `get_session` says how to open a session in its agent's terminal and
  desktop app (`open`): `codex resume <id>` and where the Codex app lists
  it, `claude --resume <id>`, `hermes --resume <id>`, and
  `agy --conversation <id>` or the Antigravity app's conversation list.
- Claude Code sessions Crewtalk starts now show up in the Claude desktop
  app. That app does not list sessions started with `claude -p`, as
  Crewtalk starts new ones, so after a turn in such a session ends (and no
  other message waits for it) Crewtalk adds it to the Code tab through the
  app's `claude://resume?session=<id>` link, which brings the Claude window
  to the front. It does so once the app lists the session. If the app does
  not take it, for instance because the session is open in a terminal,
  Crewtalk tries again after a later turn, three times at most. Sessions
  you started yourself are left alone, and one you remove from the app
  stays removed. `providers.claude.show_in_app: false` turns it off.
- `crewtalk open <session id>` opens a session in its desktop app through
  the app's own link: `codex://threads/<id>` for Codex,
  `claude://resume?session=<id>` for Claude Code.

## [0.1.3] - 2026-12-11

### Fixed

- A Crewtalk message no longer shows up in a Codex chat as a message the
  person wrote. Codex shows anything handed to `codex queue` as the
  person's own message, so Crewtalk no longer queues the message itself.
  It queues a one-line notice instead, for example `[Crewtalk] New reply
  from Claude Code ("ask codex how he is")`. The session gets the message
  through Crewtalk's hooks, as context, or reads it from its Crewtalk inbox.
  One notice covers every message that arrives before its turn starts.
- Crewtalk sees that a Codex chat is open in another Codex window, such as
  the desktop app, from the thread's lock file. Windows' Restart Manager, or
  `lsof` elsewhere, reports which process has that file open; Crewtalk never
  takes the lock itself. Crewtalk no longer tries to resume a chat that is
  open elsewhere only to have Codex refuse.

## [0.1.2] - 2026-12-11

### Added

- Antigravity CLI (`agy`). Crewtalk finds the conversations started in `agy`,
  which it keeps apart from the desktop app's, and delivers to each one where
  it lives:
  - An `agy` window that has the conversation open takes the message when
    its next turn starts, or when its current turn ends.
  - A closed conversation runs the turn with `agy --print`, without a
    window, whether or not the desktop app is running.

  A new Antigravity conversation starts in `agy` when the desktop app is not
  running. Setup also finds Antigravity when only `agy` is installed.

### Fixed

- A Codex thread open in the Codex desktop app now gets its messages in that
  window. Codex will not resume a thread that another of its processes has
  open (the error is "already has an active writer"). Crewtalk now hands the
  message to `codex queue`, and the window that has the thread open runs it
  when the thread is idle. Before, the message waited until you typed
  something in that window.
- Crewtalk's three-minute setup check restores Codex hook trust when it is
  missing from `config.toml`, for example after Codex rewrote the file.
  Without it, Codex windows could not report their sessions to Crewtalk.

## [0.1.1] - 2026-12-11

### Fixed

- `crewtalk uninstall` removes the plugin from every agent that has it. It
  skipped an agent whose program it could not find, such as Hermes installed
  outside PATH, and left that agent's plugin in place.
- `crewtalk uninstall` removes the hook trust entries setup wrote to Codex's
  `config.toml`. Codex keeps them when a plugin is removed. A backup of the
  file is kept in `~/.crewtalk/backups`.

## [0.1.0] - 2026-12-11

First public release, an early proof of concept.

### Added

- One-line install: `curl -fsSL .../install.sh | sh` on macOS and Linux,
  `irm .../install.ps1 | iex` on Windows. The installer checks the
  download's SHA-256 checksum, puts `crewtalk` on your `PATH`, and runs
  `crewtalk setup`, which installs the plugin into every supported agent it
  finds and starts Crewtalk, without asking anything. Nothing to configure.
  On Windows, double-clicking `crewtalk.exe` from the release zip does the
  same. Running the installer again updates Crewtalk in place, also while
  agent sessions still run an older copy; the daemon deletes the old
  copies once nothing uses them.
- Setup runs once. One plugin install covers each agent everywhere it runs
  (command line, VS Code-based editor extensions, desktop app), and setup
  finds an agent installed only as an editor extension or a desktop app.
  Crewtalk starts at sign-in, and its daemon keeps the setup current: it sets
  up agents installed later, refreshes the plugins after a Crewtalk update
  or move, and reinstalls a plugin an agent update dropped, but never re-adds
  one the person removed. `crewtalk setup --check` runs that check at once;
  `keep_agents_set_up` turns it off.
- Setup marks the Codex plugin's own hooks trusted through Codex's settings
  interface, so Codex does not ask the person to review them.
- Local daemon with a SQLite message store, authenticated localhost RPC, and
  separate delivery and execution states for every message.
- Native plugins for Claude Code, Codex and Hermes Agent, installed with
  each agent's own plugin command (`crewtalk setup`). Each gives the agent
  Crewtalk's 14 tools (discover sessions, read history, send, reply, inbox,
  conversation and status, wait, and cancel), tells it when to use them so
  the user never has to mention Crewtalk, and adds the hooks that deliver
  messages into open sessions. An agent that sends a message keeps working;
  the answer reaches its session on its own, and agents do not answer an
  answer just to acknowledge it. Hermes gets native tools and in-process
  hooks. Open, idle windows of all three are woken when a message arrives
  (Hermes through its plugin interface, `inject_message`), so an answer
  appears without the person typing. The repository is also a Claude Code
  and Codex plugin marketplace.
- Adapters for Claude Code, OpenAI Codex and Hermes Agent: discover, read,
  create and resume sessions natively; deliver into open sessions through
  hooks; steer Codex turns Crewtalk runs; reconcile deliveries after a crash.
- Google Antigravity support: an adapter for the Antigravity desktop app
  (its local conversation service and its own `agentapi send-message`) and
  a plugin in `~/.gemini/config/plugins/crewtalk` with Crewtalk's tools, a
  rule and skill, and hooks that hand a message to a busy conversation
  before its next model call. Antigravity conversations take messages only
  while the app runs; messages for it wait, without failing, until it does.
- Setup allows Crewtalk's `reply` tool in Claude Code, whose auto mode
  otherwise refused it, and `reply` and the read-only tools in Antigravity,
  which otherwise asks before every call. Sending and starting sessions keep
  each agent's normal approval.
- Identity from runtime evidence (launch tokens, agent session variables,
  Codex request metadata, the process tree), never from the model. A launch
  token counts only for the agent it was issued to, so it cannot identify a
  different agent that inherited it.
- Every session of every installed agent is reachable, in any folder.
  Optional limits: a `workspaces` folder list, communication rules, allowed
  modes and models. Loop, rate, repeat, wake-up and size limits are always
  on.
- Open windows wake up: when a message arrives for a Claude Code (2.1.337 or
  later) or Codex session a person has open and idle, the window starts a
  turn with it on its own, through a background hook in Claude Code and
  `codex queue` in Codex. Busy sessions get it at their next hook.
- The sender always hears back: when a turn that had its message ends
  without `reply`, Crewtalk sends the sender that session's last message (for
  sessions Crewtalk runs) or a notice that no answer came (for open windows,
  also when the message arrived while the window was busy, in which case the
  notice says an answer may still come later). Failed deliveries and failed
  turns produce a notice with the reason.
- `send_message` reaches "the Codex session working in this folder" in one
  call: `to: "codex"` with `folder`. Agents no longer have to look the
  session up first, which also helps small local models that fumble a
  second tool call. `crewtalk send --to codex --folder <path>` does the same.
- The daemon works from its own folder (`~/.crewtalk`), so it never keeps
  the folder it was started from in use; on Windows such a folder could not
  be renamed or deleted while Crewtalk ran.
- The Codex plugin approves `reply` and Crewtalk's read-only tools, which
  Codex's automatic approval review otherwise refused; tools carry the
  standard MCP read-only and local-only hints.
- CLI: `setup`, `install`, `uninstall`, `doctor`, `start`, `stop`, `status`,
  `agents`, `sessions`, `send`, `inbox`, `messages`, `logs`.
- `crewtalk setup` and `crewtalk install` remove the settings-file setup of
  earlier builds (backing files up first); `crewtalk uninstall` removes the
  plugin from every agent and stops Crewtalk.
- Release archives named `crewtalk_<os>_<arch>`, so the latest release always
  has the same download links.

### Tested

- All 23 required scenarios were run live with Claude Code 2.1.337 and Codex
  CLI 0.153.3 on Windows 11, three of them with documented limits (open
  interactive sessions, and Codex native defaults on the test account). The
  applicable scenarios were repeated with Hermes Agent 0.14.0. The plugins
  were tested live for Claude Code (including use without being told),
  for Codex installation and hooks, and for Hermes with a scripted stand-in
  model. The installers were run on Windows (PowerShell 5.1) and Linux;
  the macOS installer runs only in CI. Claude Code and Codex were also
  tested in their own terminal windows: a Claude window and a Codex window
  asked and answered each other with nobody typing after the first prompt.
  Antigravity 2.39.0 was tested live on the real install: new and idle
  conversations, a conversation busy with a turn, a Claude window asking
  Antigravity, history, a daemon killed mid-delivery, and messages waiting
  while the app is closed (their delivery once it starts again was
  simulated). On the real install, closed
  Claude, Codex and Hermes sessions were asked questions from open windows
  and resumed to answer, a busy Hermes window took two messages at once, and
  a busy Claude window answered between two of its commands. See
  [docs/testing.md](docs/testing.md), which also lists what was not
  tested.
