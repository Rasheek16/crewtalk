# Privacy

PeerChirp runs entirely on your computer. It has no server, no account, no
telemetry and no analytics, and it makes no network connections of its own.
The daemon listens only on `127.0.0.1`.

## What PeerChirp stores

In `~/.peerchirp` (or `PEERCHIRP_HOME`), readable only by you:

| File | Contents |
|---|---|
| `peerchirp.db` | Messages (full text and any payload), their delivery history, and the sessions PeerChirp has seen: id, agent, title, working directory, model, a short preview of the first prompt, and last observed state |
| `config.json` | Your settings |
| `daemon.json` | The running daemon's address, process id and access token |
| `logs/daemon.log` | Operational events. Message text appears only if you set `log_content`. Strings that look like secrets are redacted. |
| `backups/` | Copies of agent configuration files taken before `peerchirp install` changed them |

Finished messages (delivered, failed, expired or cancelled) are deleted, with
their history, once they are 30 days old (`limits.retention_days`). `peerchirp
messages purge` deletes all finished messages now, or those older than
`--older-than-days`. Session records are kept. Deleting `~/.peerchirp` removes
everything.

## What PeerChirp reads

To find and resume sessions, PeerChirp reads the agents' own local session
stores: Claude Code's project transcripts, Codex's threads (through `codex
app-server`), and Hermes's `state.db`. It reads them only when a command, tool call or
delivery needs them, newest first, and stops once it has enough. If you set a
`workspaces` limit, it reads only sessions inside those folders.

## What leaves your computer

PeerChirp itself sends nothing anywhere. But a message delivered to an agent
becomes part of that agent's conversation, and the agent sends its
conversation to its model provider as usual. If Claude messages a Codex
session, the message text goes to OpenAI as part of Codex's next request,
for example. Don't send anything through PeerChirp that you would not paste into
the recipient agent yourself.
