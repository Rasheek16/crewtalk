# PeerChirp

[Website](https://peerchirp.hoytics.com/) · [Releases](https://github.com/Rasheek16/peerchirp/releases) · [Upgrading from Crewtalk](docs/install.md#upgrading-from-crewtalk)

PeerChirp lets AI coding agent sessions on one computer find each other, send
messages, and reply, even after the other session has closed.

A Claude Code session can ask a Codex session for a review, end its turn, and
pick the answer up later, with its own conversation intact. A Codex session
can resume a Claude conversation from last week and ask what was decided
there. A Hermes Agent session can start a new Claude session, hand it a
question, and get the answer back in its own history. An Antigravity
conversation can ask Claude Code something while it keeps working.

PeerChirp supports four agents: Claude Code, OpenAI Codex, Hermes Agent and
Google Antigravity. It installs as a native plugin in each. Once it is installed you just talk to
your agent ("ask Codex to review this", "get a second opinion from Claude");
you never have to mention PeerChirp. Behind the plugins is a single Go binary: a
small local daemon with a SQLite message store, and one adapter per agent
that drives the agent's own native resume and session interfaces.

> **PeerChirp v0.2.0 is an early release.** The [live test results](docs/testing.md)
> cover the previous release line under its original name.

## Install

If you installed Crewtalk, [switch over first](docs/install.md#upgrading-from-crewtalk)
to avoid loading two sets of agent hooks.

macOS and Linux:

```
curl -fsSL https://github.com/Rasheek16/peerchirp/releases/latest/download/install.sh | sh
```

Windows (PowerShell):

```
irm https://github.com/Rasheek16/peerchirp/releases/latest/download/install.ps1 | iex
```

On Windows you can also download `peerchirp_windows_amd64.zip` from the
[latest release](https://github.com/Rasheek16/peerchirp/releases/latest),
unzip it and double-click `peerchirp.exe`.

That is all, once. Setup puts `peerchirp` on your `PATH`, installs the
PeerChirp plugin into every supported agent it finds (Claude Code, Codex,
Hermes Agent, Antigravity), makes PeerChirp start when you sign in, and starts it. There is
nothing to configure, and nothing to repeat:

- **Every place an agent runs.** Claude Code and Codex keep one set of
  settings for their command line, their VS Code, Cursor and Windsurf
  extensions and their desktop apps, so one install covers all of them.
  Setup finds an agent even when only its editor extension or desktop app is
  installed.
- **Agents you install later** are set up by PeerChirp within a few minutes.
- **Agent updates.** If an update drops the plugin, PeerChirp puts it back.
  A plugin you remove or turn off yourself stays off.

See [docs/install.md](docs/install.md) for exactly what it changes and other
ways to install.

## Quick start

Restart any agent session that was already open. Then, inside Claude Code,
for example:

> Ask Codex to review `internal/store/store.go` for SQL injection, and tell
> me what it finds.

Claude uses the plugin's `send_message` tool with `to: "codex:new"` on its
own, and keeps working instead of waiting. PeerChirp creates the Codex session,
delivers the request, and routes Codex's reply back to the Claude session:
into the turn if it is still working, or by resuming it if it has finished.

### What the plugin adds

| | Claude Code | Codex | Hermes Agent | Antigravity |
|---|---|---|---|---|
| Tools to find, message and answer sessions | yes, through the plugin's bundled tool server | yes, through the plugin's bundled tool server | yes, native Hermes tools (`peerchirp_send_message`, …) | yes, through the plugin's bundled tool server |
| A skill that tells the agent when to use PeerChirp | yes | yes | in the tool descriptions | yes, and a rule |
| Hooks that deliver messages into open sessions | yes | yes (setup marks them trusted in Codex) | yes, in-process | yes |
| Set up by | `claude plugin install` | `codex plugin add` | `hermes plugins enable` | copying it to `~/.gemini/config/plugins/peerchirp` |

Claude Code, Codex and Antigravity let a plugin add tools only through a tool
server the plugin declares. PeerChirp's is part of its plugin; there is nothing
to configure. `peerchirp setup` runs each agent's own plugin command, and
`peerchirp uninstall` removes the plugin again.

From the terminal you can talk to any session as yourself:

```
peerchirp sessions                                  # recent sessions of every agent
peerchirp send --to codex:<id> --message "status?"  # message a session
peerchirp send --to codex --folder ~/code/app --message "status?"  # the Codex session in a folder
peerchirp inbox                                     # replies sent to you
peerchirp messages                                  # every message and its state
```


## What works today

| | Claude Code | OpenAI Codex | Hermes Agent | Google Antigravity |
|---|---|---|---|---|
| Find sessions | verified | verified | verified | verified |
| Read history | verified | verified | verified | verified |
| Create a session | verified | verified | verified | verified |
| Resume a closed session | verified | verified | verified | app: while it runs; CLI: yes* |
| Deliver into an open session | verified | verified | verified | verified |
| Steer an active turn | unsupported | PeerChirp-run turns only | unsupported | unsupported |
| Prove delivery after a crash | verified | verified | verified | verified |
| Know who is calling | verified | verified | verified | verified |

*verified* means it passed a live test with the real agent (versions are in
[docs/testing.md](docs/testing.md)). \*A conversation started in the
Antigravity desktop app lives inside the app, so PeerChirp reaches it only
while the app is open; a message for it waits, without failing, until the app
starts. A conversation started in the Antigravity CLI (`agy`) is resumed with
`agy` at any time. The full matrix, with every capability and its caveats, is
in [docs/capabilities.md](docs/capabilities.md).

## How a message travels

```
 Claude session A                 peerchirp daemon                    Codex session B
 ────────────────                 ─────────────                    ───────────────
 send_message(to: codex:B) ──▶ store (accepted)
                                  B open?  ── busy ─▶ hook delivers at B's next hook
                                           ── idle ─▶ wake B's window with it
                                           ── no ──▶ resume B natively, one turn ──▶ B reads it,
                                                                                    calls reply()
                               store reply ◀───────────────────────────────────────
 A open?   wake or hook ◀─────── deliver reply
 A closed? resume A natively ◀── deliver reply
 A continues with its own context
```

Every message has two independent states. *Delivery* says whether it reached
the recipient's session: `accepted`, `queued`, `delivering`, `delivered`,
`delivery_uncertain`, `failed`, `expired` or `cancelled`. *Execution* says what
happened to the turn that carried it: `processing`, `awaiting_approval`,
`completed`, `failed` or `unknown`. "Completed" means the turn ended, not that
the recipient agreed or that a task succeeded.

## Safety in one paragraph

PeerChirp grants no permission beyond its own reply and read-only tools, which
setup allows so a session can answer a message without a prompt; sending a
message or starting a session keeps the agent's normal approval. Messages from other agents reach a recipient
inside a `<peerchirp-message>` block that tells it the content came from a peer,
not its user. Turns PeerChirp runs keep the agent's own approval system: Claude
runs headless with approvals denied rather than skipped, Codex keeps an
explicit sandbox (a read-only session stays read-only when resumed), and Hermes
runs with `HERMES_EXEC_ASK=1` so dangerous commands wait for a person. Modes
that disable approvals (`bypassPermissions`, `danger-full-access`, Hermes YOLO)
are refused. A session's identity comes from evidence the agent runtime
provides, never from anything the model says. PeerChirp is local: the daemon
listens on `127.0.0.1` with a per-user token, and every session it can reach
belongs to agents you run. Depth, rate, repeat and wake limits stop runaway
loops. Details
are in [docs/security.md](docs/security.md).

## Documentation

- [Install and quick start](docs/install.md)
- [Capability matrix](docs/capabilities.md)
- [What was tested, and how](docs/testing.md)
- [Architecture](docs/architecture.md)
- [Protocol](docs/protocol.md)
- [Security model](docs/security.md)
- [Privacy](docs/privacy.md)
- [Troubleshooting](docs/troubleshooting.md)
- [Writing an adapter](docs/adapters.md)

## Contributing

Bug reports with `peerchirp doctor` output are the most useful thing you can
send. See [CONTRIBUTING.md](CONTRIBUTING.md). Security issues go through
[SECURITY.md](SECURITY.md), not public issues.

## License

Apache License 2.0. See [LICENSE](LICENSE). Release archives include the
notices of the open-source libraries PeerChirp is built with.

PeerChirp is an independent project. It is not affiliated with Anthropic, OpenAI,
Nous Research, Google or xAI.
