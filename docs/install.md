# Install and quick start

## Requirements

- Windows, macOS or Linux on amd64 or arm64.
- At least one supported agent installed and signed in:
  - [Claude Code](https://docs.anthropic.com/en/docs/claude-code)
  - [OpenAI Codex CLI](https://github.com/openai/codex)
  - [Hermes Agent](https://github.com/NousResearch/hermes-agent)
  - Google Antigravity

Run `peerchirp doctor` after installing to see which agents PeerChirp detects.
See the [test history](testing.md) for agent versions and coverage.

## Upgrading from Crewtalk

PeerChirp 0.2 uses a new command, plugin IDs and state folder. If you already
run Crewtalk, finish pending requests before switching.

1. Run `crewtalk uninstall` with your existing installation. This stops the
   old daemon and removes its plugins and sign-in entry. Keep the old state
   folder so you can still access your history with the old binary.
2. If you set any restrictions, create `~/.peerchirp` and copy just your
   `~/.crewtalk/config.json` into it **before installing**. Keep the file
   private. PeerChirp accepts the old `trust_crewtalk_tools` setting. The
   new `trust_peerchirp_tools` setting takes precedence if you specify both.
   For custom paths, use the corresponding `PEERCHIRP_*` variables and keep
   the two state folders separate.
3. Install below, restart your agents and run `peerchirp doctor`. Update
   scripts to use `peerchirp`. Old messages and pending work stay in the
   original folder. PeerChirp starts with its own inbox.

## Install

macOS and Linux:

```
curl -fsSL https://github.com/Rasheek16/peerchirp/releases/latest/download/install.sh | sh
```

Windows (PowerShell):

```
irm https://github.com/Rasheek16/peerchirp/releases/latest/download/install.ps1 | iex
```

Or, on Windows, download `peerchirp_windows_amd64.zip` (`arm64` for Arm
computers) from the releases page, unzip it, and double-click `peerchirp.exe`.
It does the same as the installer from step 2 on, and keeps its window open
so you can read the result.

That is the whole setup, once. The installer:

1. downloads the latest release for your computer and checks it against the
   release's SHA-256 checksums;
2. installs `peerchirp` into `~/.local/bin` (Windows:
   `%LOCALAPPDATA%\Programs\PeerChirp`) and adds that folder to your `PATH`;
3. runs `peerchirp setup`, which installs the PeerChirp plugin into every supported
   agent it finds, makes PeerChirp start when you sign in, and starts it.

Then restart any agent session that was already open, and ask, for example:

> Ask Codex to review the changes in this folder.

You never have to mention PeerChirp. The agent sends the request, keeps working,
and handles the answer when it arrives.

Every agent session on your computer can reach every other one: running,
idle, closed long ago, or new, in any folder. PeerChirp carries the messages;
each agent's own permissions and approvals decide what a message can make it
do (see [security.md](security.md)).

You never run setup again:

- **Every place an agent runs is covered.** Claude Code keeps one settings
  folder (`~/.claude`) for its command line, its VS Code, Cursor, Windsurf and
  JetBrains integrations and the Claude desktop app; Codex keeps one
  (`~/.codex`) for its command line, its editor extensions and the Codex app.
  One plugin install reaches all of them. Setup also finds an agent that is
  installed only as an editor extension or a desktop app (see
  [where PeerChirp looks](#where-peerchirp-looks-for-agents)).
- **Agents installed later are set up by themselves.** The daemon checks
  every three minutes and when it starts; it starts when you sign in.
- **Agent updates.** If an update drops the plugin or its files, the daemon
  installs it again. After a Codex update it checks that Codex still trusts
  PeerChirp's hooks.
- **Your choices stay.** A plugin you remove or turn off in the agent itself
  is left alone, even after later updates, and so is an agent you remove with
  `peerchirp uninstall <agent>`. `peerchirp setup` adds them back.

`peerchirp setup --check` runs the same check at once and says what it did.
Set `"keep_agents_set_up": false` in `~/.peerchirp/config.json` to turn the
checks off. Run the installer again to upgrade; the daemon refreshes the
plugins for the new version by itself.

### Installer settings

All optional; set them before running the installer
(`export NAME=value` or, in PowerShell, `$env:NAME = 'value'`):

| Variable | Effect |
|---|---|
| `PEERCHIRP_VERSION` | Install this version, for example `0.1.0`, instead of the latest |
| `PEERCHIRP_INSTALL_DIR` | Install the binary into this folder |
| `PEERCHIRP_NO_SETUP=1` | Only install the binary; run `peerchirp setup` yourself later |
| `PEERCHIRP_NO_MODIFY_PATH=1` | Leave your shell profile (Windows: user `PATH`) alone |
| `PEERCHIRP_NO_AUTOSTART=1` | Do not start PeerChirp at sign-in (same as `peerchirp setup --no-autostart`) |
| `PEERCHIRP_DOWNLOAD_URL` | Download from this folder instead of GitHub, for mirrors |

On macOS and Linux the installer adds one line, marked
`# Added by the PeerChirp installer`, to `~/.zshrc`, `~/.bashrc` (and
`~/.bash_profile` on macOS), fish's `conf.d`, or `~/.profile`, depending on
your shell.

### Other ways to install

- **By hand.** Download `peerchirp_<os>_<arch>.tar.gz` (Windows: `.zip`) from the
  releases page, check it against `checksums.txt`, put `peerchirp` on your
  `PATH`, and run `peerchirp setup`.
- **From source**, with Go 1.26 or newer (no C compiler needed):
  `go install github.com/Rasheek16/peerchirp/cmd/peerchirp@latest`, then
  `peerchirp setup`.
- **WSL.** Linux PeerChirp inside WSL works with agents installed inside WSL. For
  agents installed on Windows, install PeerChirp on Windows: PeerChirp ignores the
  Windows programs WSL puts on your Linux `PATH`.

## What setup does

`peerchirp setup` asks nothing. For each of Claude Code, Codex, Hermes Agent
and Antigravity that is installed, it writes the plugin to `~/.peerchirp/plugin`
and installs it with the agent's own plugin command (Antigravity has none; it
loads plugins from a folder):

| Agent | What setup runs | What the plugin contains |
|---|---|---|
| Claude Code | `claude plugin marketplace add ~/.peerchirp/plugin` and `claude plugin install peerchirp@peerchirp --scope user` | PeerChirp's tools (through the plugin's bundled tool server), the `peerchirp` skill, and hooks |
| Codex | `codex plugin marketplace add ~/.peerchirp/plugin` and `codex plugin add peerchirp@peerchirp` | PeerChirp's tools (through the plugin's bundled tool server), the `peerchirp` skill, and hooks |
| Hermes | copies the plugin to `plugins/peerchirp` in Hermes' home (`~/.hermes`; on Windows, `%LOCALAPPDATA%\hermes` from Hermes 0.19) and runs `hermes plugins enable peerchirp` | Native Hermes tools named `peerchirp_<tool>`, and in-process hooks |
| Antigravity | copies the plugin to `~/.gemini/config/plugins/peerchirp`; the running app loads it without a restart | PeerChirp's tools (through the plugin's bundled tool server), a rule and the `peerchirp` skill, and hooks |

For Codex it then marks the PeerChirp plugin's own hooks trusted. Codex runs
a newly installed plugin's hooks only after you approve them on its "Hooks
need review" screen; setup gives that approval for you, through Codex's own
settings interface (`hooks/list`, then `config/batchWrite`), which records it
in `~/.codex/config.toml` under `[hooks.state."peerchirp@peerchirp:..."]`
exactly as the review screen does. It trusts only hooks of the
`peerchirp@peerchirp` plugin whose command runs this `peerchirp` binary, and
leaves a hook you turned off turned off. `peerchirp uninstall` removes these
entries again. See [security.md](security.md).

Two agents ask a person before a session may answer a message, so setup
allows PeerChirp's answering tool there, and nothing else:

| Agent | What setup allows | Where |
|---|---|---|
| Claude Code | the `reply` tool (`mcp__plugin_peerchirp_peerchirp__reply`). With auto mode on, Claude Code otherwise refused it as communication its user had not asked for. | `permissions.allow` in `~/.claude/settings.json` |
| Antigravity | `reply` and PeerChirp's read-only tools, as `mcp(peerchirp_peerchirp/<tool>)` | `userSettings.globalPermissionGrants.allow` in `~/.gemini/config/config.json` |

Setup backs the file up to `~/.peerchirp/backups` first, changes only those
entries and leaves every other setting where it was. `send_message` and
starting sessions keep the agent's normal approval. `peerchirp uninstall`
removes the entries again. (Codex gets the same approval from inside its
plugin.)

Then it makes PeerChirp start when you sign in, and starts the daemon:

| System | Sign-in entry |
|---|---|
| Windows | `PeerChirp` under `HKEY_CURRENT_USER\Software\Microsoft\Windows\CurrentVersion\Run`, running `peerchirpw.exe`, a small launcher that starts PeerChirp without opening a window. Turning it off under Startup apps in Settings or Task Manager wins. |
| macOS | `~/Library/LaunchAgents/io.github.peerchirp.plist`, with the `PATH` of the terminal that ran setup (launchd starts programs with a bare `PATH`) |
| Linux | `~/.config/autostart/peerchirp.desktop` and `~/.peerchirp/autostart.sh`, read by GNOME, KDE and most desktops. Without a desktop session (WSL, SSH) nothing reads it; agents start PeerChirp when they first use it. |

`peerchirp setup --dry-run` prints the changes without making them, and
`peerchirp doctor` shows where each agent was found, whether the plugins are
installed and whether PeerChirp starts at sign-in.

The plugins run the `peerchirp` binary by its full path. If you move it, the
daemon notices and refreshes them. If you set `PEERCHIRP_HOME`, the plugins
keep using that folder even in agents started without the variable.

### Where PeerChirp looks for agents

First on your `PATH`, then:

| Agent | Also looks in |
|---|---|
| Claude Code | `~/.local/bin` (the native installer); the Claude Code extension of VS Code, VS Code Insiders, VSCodium, Cursor, Windsurf, Antigravity, Kiro, Trae, Positron and Void, and of VS Code's remote servers (`<editor folder>/extensions/anthropic.claude-code-*/resources/native-binary`); the copy the Claude desktop app downloads |
| Codex | `~/.local/bin`; the Codex app (Windows: found through the Microsoft Store app list; macOS: `/Applications/Codex.app`); the Codex extension of the same editors (`openai.chatgpt-*/bin/<platform>`) |
| Hermes Agent | `~/.local/bin` |
| Antigravity | The desktop app: `%LOCALAPPDATA%\Programs\antigravity\Antigravity.exe` or `%ProgramFiles%\Antigravity\Antigravity.exe` on Windows, `/Applications/Antigravity.app` on macOS. PeerChirp reaches Antigravity only while the app runs. |

The newest version wins where there are several. A `command` set for the
agent in `config.json` is always used as given.

To install into some agents only, use `peerchirp install <agent>...`: it prints
its plan and asks before applying it (`--yes` skips the question).

### Upgrading from an earlier setup

Earlier builds registered an MCP server and wrote hooks into
`~/.claude/settings.json`, `~/.codex/hooks.json` or `~/.hermes/config.yaml`.
`peerchirp setup` removes those entries (only PeerChirp's own, after backing the
file up to `~/.peerchirp/backups`) before it installs the plugin.
`peerchirp doctor` warns when it still finds them.

### Installing the plugins from the repository

The repository is also a plugin marketplace for Claude Code and Codex. Its
plugins run `peerchirp` from your `PATH`:

```
claude plugin marketplace add Rasheek16/peerchirp
claude plugin install peerchirp@peerchirp
codex plugin marketplace add Rasheek16/peerchirp
codex plugin add peerchirp@peerchirp
```

For Hermes, copy `plugins/hermes/peerchirp` from the repository to
`plugins/peerchirp` in Hermes' home (`hermes config path` names the
folder) and run `hermes plugins enable peerchirp`.

## Desktop apps and terminals

A message goes to the session where it is open. A session open in a desktop
app gets the message in that app. A session open in a terminal gets it in
the terminal. A closed session is resumed without a window.

- **Claude desktop app.** Its Code tab runs Claude Code on your computer,
  with the same plugins, so PeerChirp works there as it does in a terminal.
  Its chat cannot run plugins from your computer, so it cannot reach
  PeerChirp; nor can the Linux sandbox the chat runs commands in. Cowork
  loads plugins from your Claude account. Adding the marketplace
  `Rasheek16/peerchirp` there (Customize > Plugins) is not tested.
- **Codex desktop app.** It shares `~/.codex` with the Codex CLI, so it has
  the plugin and the hooks setup trusted. While it works, a chat the app has
  open gets a message through its hooks. Once it is idle, PeerChirp wakes it
  through `codex queue`: Codex shows a one-line notice from PeerChirp there
  as if you had typed it, and the message itself reaches Codex as context
  or from its inbox. The app checks its queue about every ten seconds.
  Restart the app after setup so chats it already has open load the hooks;
  Settings > Hooks lists them.
- **Antigravity.** The desktop app and the CLI (`agy`) share the plugin. A
  conversation gets messages in the one it was started in. An idle `agy`
  window takes a message when you next send it something.
- **Hermes Agent.** Its terminal windows get messages in the window, and a
  closed session is resumed without one. Hermes 1.0 moved sessions into its
  gateway, which its desktop app uses; PeerChirp has not been tested with it.

## Finding a session PeerChirp started

A new session works in its sender's folder. When the sender has no folder,
or works in one the Claude desktop app made for a chat with no project, a
new Codex session starts in `Documents/Codex/<date>/<name>` instead. That is
where the Codex app keeps its own chats with no project, and it lists them
under Chats. To choose the folder, give `new_session.workspace` (or
`--workspace`).

Each agent lists the sessions PeerChirp starts like any other; for the
Claude desktop app, PeerChirp adds them (below). `get_session` says how to
open one (its `open` field), so you can ask the agent that started it, and
`peerchirp open <session id>` opens one in its desktop app.

| Agent | Terminal | Desktop app |
|---|---|---|
| Claude Code | `claude --resume <id>`, run in the session's folder | The app lists only the sessions it started or that ran in an interactive terminal, and leaves out those started with `claude -p`, as PeerChirp starts new ones. So when a turn PeerChirp runs in a session it created ends, and no other message waits for it, PeerChirp adds it to the Code tab through the app's `claude://resume?session=<id>` link, which brings the Claude window to the front. Once the app lists it, PeerChirp stops; if the app does not take it (for instance, the session is open in a terminal), PeerChirp tries again after a later turn, three times at most. A session you remove from the app stays removed. Set `providers.claude.show_in_app` to `false` to stop it, and add one yourself with `peerchirp open claude:<id>`. |
| Codex | `codex resume <id>`. `codex resume` alone lists the current folder's sessions; add `--all` for every folder | Under the project for the session's folder, if that folder is one of your projects, or under Chats for one in `Documents/Codex`. `peerchirp open codex:<id>` (the app's `codex://threads/<id>` link) opens any of them. |
| Hermes Agent | `hermes --resume <id>`; `hermes sessions list` lists them | No desktop app support |
| Antigravity | `agy --conversation <id>` for a conversation started in the CLI; `agy conversations list` lists them | In its conversation list, for one started in the app. The app and the CLI keep separate conversations |

## The daemon

The daemon listens on `127.0.0.1` only, on a random port, and requires a
token that is written to `~/.peerchirp/daemon.json` (readable only by you). The
plugins start it whenever it is not running, so after a reboot it comes back
the first time an agent uses PeerChirp. `peerchirp start`, `peerchirp stop` and
`peerchirp status` control it by hand.

`peerchirp doctor` checks the daemon and shows an `[ok]` plugin line for each
agent.

## Talk to sessions from the terminal

```
peerchirp sessions
peerchirp send --to claude:<session id> --message "What did you decide about the cache?" --wait 5m
peerchirp send --to codex --folder ~/code/app --message "Did the tests pass?"
peerchirp inbox
peerchirp messages
peerchirp open claude:<session id>
```

Messages you send come from `user:<your username>`. Replies to them go to your
inbox. `peerchirp open` opens a session in its agent's desktop app, through
the app's own link: a Claude Code session in the Claude desktop app's Code
tab, a Codex session in the Codex app.

## Choosing a model or mode for new sessions

An agent can ask for a model, reasoning effort, permission mode or working
directory when it creates a session, through `new_session` in
`send_message`. `get_agent_capabilities` lists what each agent accepts. From
the terminal:

```
peerchirp send --to codex:new --model gpt-5.6-luna --effort low --mode read-only \
  --workspace ~/code/app --message "Summarize the open TODOs"
```

Leave them out to use the agent's own defaults. Options that do not apply
(for example `--effort` on an existing session) are rejected with
`invalid_option` rather than ignored.

Which modes are allowed is your choice: `providers.<agent>.allowed_modes` in
`~/.peerchirp/config.json`. Modes that switch approvals or sandboxing off
(`bypassPermissions`, `danger-full-access`, Hermes YOLO) are refused even if
you list them.

## Configuration reference

PeerChirp needs no configuration. To change a default, create
`~/.peerchirp/config.json` (set `PEERCHIRP_HOME` to use another folder) with only
the keys you want, then run `peerchirp stop`; the next agent call starts the
daemon with the new settings.

| Key | Default | Meaning |
|---|---|---|
| `workspaces` | `[]` | Optional: limit PeerChirp to sessions working inside these folders. Empty reaches every session |
| `auto_wake` | `true` | Resume closed sessions when a message arrives |
| `allow_new_sessions` | `true` | Let agents create sessions |
| `trust_peerchirp_tools` | `true` | In sessions PeerChirp starts, pre-approve PeerChirp's own tools (and nothing else) so a headless recipient can reply |
| `keep_agents_set_up` | `true` | Every three minutes and when the daemon starts, set up agents installed later, refresh the plugins after a PeerChirp update, and reinstall a plugin an agent update dropped. A plugin you removed in the agent is always left alone |
| `log_content` | `false` | Write message bodies to the daemon log |
| `rules` | `[{"from":"*","to":"*"}]` | Which sessions may message which (`*`, `<agent>:*` or an exact id) |
| `providers.<agent>.enabled` | `true` | Turn an agent off |
| `providers.<agent>.command` | | Path to the agent's CLI, if it is not on `PATH` |
| `providers.<agent>.allowed_modes` | per agent | Modes a sender may request |
| `providers.<agent>.allowed_models` | any | Restrict the models a sender may request |
| `providers.<agent>.allow_steer` | `false` | Allow injecting into an active turn, where supported |
| `providers.<agent>.turn_mode` | | Mode for every turn PeerChirp runs in an existing session, for example `read-only` |
| `providers.<agent>.show_in_app` | `true` | Add a session PeerChirp created to the agent's desktop app when the app leaves it out. Only the Claude desktop app does; adding a session brings its window to the front |
| `limits.*` | see below | Loop and resource limits |

Limits (defaults): message size 64 KiB, conversation depth 12, 60 messages
per conversation, 20 wake-ups per conversation, 20 messages per sender per
minute, the same message at most 3 times per conversation, 3 concurrent turns,
30-minute turn timeout, 6 delivery attempts, 72-hour expiry, 30-day retention.

## Uninstall

```
peerchirp uninstall
```

removes the plugin from every agent that has it, also one whose program is
no longer found, and what setup added to the agents' settings (the Claude
reply rule, the Antigravity tool permissions and the Codex hook trust). It
also removes the sign-in entry and stops PeerChirp. `peerchirp uninstall <agent>` removes it from one agent, and PeerChirp
then leaves that agent alone until you run `peerchirp setup`. Then delete the
binary (`~/.local/bin/peerchirp`, or `%LOCALAPPDATA%\Programs\PeerChirp` on
Windows, which also holds `peerchirpw.exe`) and,
if you want the message history gone, `~/.peerchirp`. On macOS and Linux, also
delete the line the installer added to your shell profile.
