# Security model

Crewtalk connects programs that can run commands on your computer. Its job is
to carry messages between them without becoming a way around the controls
each agent already has. This page says what Crewtalk protects against, how,
and where the limits are.

## What Crewtalk assumes

- **Trusted:** you, the operating-system account Crewtalk runs under, the agent
  CLIs you installed, and their configuration.
- **Not trusted:** message content. Anything an agent writes may have come
  from a prompt injection in a file, a web page or another agent's output.
  Crewtalk treats every message as untrusted text.
- **Out of scope:** other users or malware running under your own account.
  They can already read your agents' sessions and credentials directly.
  Crewtalk does not try to defend against them, but it doesn't make that worse:
  its files are readable only by you.

## Messages never carry authority

- A message reaches the recipient inside a `<crewtalk-message>` block that
  names the sender, followed by a note saying it came from a peer and that
  the recipient's own user instructions, permissions and approvals still
  apply. A message cannot pose as the recipient's user.
- Crewtalk never approves anything. Turns Crewtalk runs keep each agent's approval
  system working, and anything that would need a person is denied or left
  waiting:
  - **Claude Code** runs headless with `--permission-prompts none`, so
    approval prompts are denied, not skipped. Every turn gets an explicit
    `--permission-mode`, so a turn never inherits a `bypassPermissions`
    default from your settings.
  - **Codex** runs every turn with an explicit sandbox. A resumed session
    keeps the sandbox it was created with (`read-only` stays `read-only`).
    Approval requests during Crewtalk's turns are declined.
  - **Hermes** runs with `HERMES_EXEC_ASK=1`, so commands it considers
    dangerous wait for a person. Crewtalk never uses `hermes -z`, which skips
    approvals, and refuses to run Hermes at all when its approvals are
    switched off.
  - **Antigravity** runs Crewtalk's turns in the app, with the app's own
    approvals: a step that needs approval waits for a person in the app.
- Modes that disable approvals or sandboxing (`bypassPermissions`,
  `danger-full-access`, Hermes YOLO) are refused, even if you list them in
  `allowed_modes`.
- `trust_crewtalk_tools` (on by default) pre-approves only Crewtalk's own tools
  in turns Crewtalk runs, so a headless recipient can reply. No other tool is
  pre-approved.
- In Codex sessions a person runs, the Codex plugin marks `reply` and
  Crewtalk's read-only tools (`whoami`, `list_agents`,
  `get_agent_capabilities`, `list_sessions`, `search_sessions`,
  `get_session`, `get_inbox`, `get_message_status`, `get_conversation`,
  `wait_for_messages`) as approved. Without this, Codex's automatic
  approval review refused replies to other sessions as disclosures to an
  untrusted party. `send_message`, `cancel_message` and
  `get_session_history` keep the session's normal approval. Every Crewtalk
  tool reaches only agent sessions on this computer.
- For the same reason, setup allows Crewtalk's `reply` tool in Claude Code
  (one entry in `permissions.allow` in `~/.claude/settings.json`; with auto
  mode on, Claude Code refused `reply` as communication its user had not
  asked for), and `reply` and the read-only tools above in Antigravity
  (`mcp(crewtalk_crewtalk/<tool>)` entries in
  `userSettings.globalPermissionGrants.allow` in
  `~/.gemini/config/config.json`). Setup backs each file up first, changes
  only its own entries, and `crewtalk uninstall` removes them. With the
  Codex hook trust described below, these are the only permissions Crewtalk
  adds to your agents' settings.
- When a message wakes a session a person has open and that session ends
  its turn without replying, Crewtalk tells the sender only that no answer
  came. It never forwards what an open session wrote, so a refusal stays a
  refusal. (For a session Crewtalk runs for the sender, Crewtalk forwards that
  session's last message.)

These rules were tested live for Claude Code, Codex and Hermes (scenario 19 in
[testing.md](testing.md)).

**Limit:** an agent's approval system is only as strict as its
configuration. If your Codex session runs in `workspace-write`, a peer's
message can lead it to write files in that workspace, just as your own
prompt could. Hermes's file tools do not ask for approval at all. Choose the
modes you allow for Crewtalk sessions with that in mind, and consider
`providers.<agent>.turn_mode` (for example `read-only`) for turns Crewtalk runs
in existing sessions.

## Identity cannot be spoofed by a model

The `from` field of a message is set by Crewtalk from runtime evidence: a
launch token, Codex's per-call metadata, the agent's own session
environment, or the agent process found in the operating system's process
tree (see [architecture.md](architecture.md#identity)). The model cannot pass
an identity, and an unidentified caller cannot send. Session ids are
validated so they can never be read as a command-line flag or a path.

## Every session of yours, nothing else

Crewtalk carries messages between the agent sessions of the user it runs as,
on one computer. By default every session of every installed agent is
reachable, in any folder, and agents can create sessions in any existing
folder. That is the point of Crewtalk, and it means a message can wake a
session in another project: the protections above (each agent's own
approvals and sandbox, and the limits below) are what bound what the message
can make that session do.

Crewtalk never reaches another user's sessions or another computer: it reads
only your own agents' session stores, and its daemon accepts only local
connections that present the token in your `~/.crewtalk`.

To narrow it, list folders under `workspaces` in `~/.crewtalk/config.json`:
sessions outside them become `session_not_found`, callers outside them are
refused, and new sessions can be created only inside them. `rules` can
restrict which sessions may message which.

## Loops and floods

Agents that answer each other can loop. Crewtalk enforces limits that agents
cannot change:

- conversation depth (default 12 hops);
- messages per conversation (60) and per sender per minute (20);
- the same message repeated in one conversation (3);
- automatic wake-ups per conversation (20);
- queue sizes, concurrent turns (3), turn timeout (30 min), message size (64 KiB).

A refused message fails with `loop_detected` or `limit_exceeded`, and a
person has to start a new conversation.

## The daemon

- Listens on `127.0.0.1` only, on a random port.
- Every request must carry a random bearer token, which is stored in
  `~/.crewtalk/daemon.json` with permissions `0600`.
- Crewtalk creates its folder (`~/.crewtalk`, which holds the database) readable
  only by you (`0700`). The token, configuration, log and backup files are
  `0600`.
- Message bodies are not logged unless you set `log_content`. Strings that
  look like tokens or keys are redacted from the log either way.
- The daemon removes the variables agents set for their own sessions from
  its environment (identity, entrypoint, messaging sockets and tokens,
  sandbox flags, the Antigravity language server's address and token), so
  agents it starts never inherit the session that started it. The person's
  own setup, such as `CLAUDE_CONFIG_DIR`, `CODEX_HOME` and API keys, stays.

## Installer

The one-line installer downloads a release over HTTPS from GitHub and refuses
it unless its SHA-256 checksum matches the release's `checksums.txt`. It
installs into your user folders only and needs no administrator rights. It
then runs `crewtalk setup`, which installs Crewtalk through each agent's own
plugin command (`claude plugin`, `codex plugin`, `hermes plugins`);
`crewtalk setup --dry-run` and `crewtalk install <agent>` show every change
before making it. When it removes the settings-file setup of earlier builds,
it backs the file up first, refuses to edit a file it cannot parse, and
removes only Crewtalk's own entries. `crewtalk uninstall` removes the plugin.

**Codex hook trust.** Codex runs a plugin's hooks only after the person
approves them, because hooks run outside Codex's sandbox. Setup gives that
approval for Crewtalk's own hooks, so the person is not asked: it reads
Codex's hook list through Codex's app-server, and records trust through
Codex's own settings interface, the same entry Codex's review screen writes.
It trusts a hook only when the hook belongs to the `crewtalk@crewtalk` plugin
and its command runs the `crewtalk` binary that is doing the setup, so a
changed plugin copy or another plugin is never trusted, and a hook the
person turned off stays off. Codex records a hash of each hook: if the hook
command changes, Codex asks again until Crewtalk's setup (or its daemon,
after a Crewtalk update) trusts the new command. `crewtalk doctor` warns
when a Crewtalk hook awaits review.

**Keeping the setup current.** The daemon runs the agents' own plugin
commands by itself when it finds an agent that was not set up, after a
Crewtalk update, and when an agent update dropped the plugin. It never
re-adds a plugin the person removed or turned off in the agent, or removed
with `crewtalk uninstall <agent>`; `crewtalk setup` is the only way back. It
records what it did in `~/.crewtalk/setup.json` and the daemon log.
`"keep_agents_set_up": false` turns it off.

**Start at sign-in.** Setup adds a per-user sign-in entry (see
[install.md](install.md#what-setup-does)); it needs no administrator rights,
and `crewtalk uninstall` removes it.

## Reporting a vulnerability

See [SECURITY.md](../SECURITY.md).
