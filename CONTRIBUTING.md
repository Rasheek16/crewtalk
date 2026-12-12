# Contributing to PeerChirp

Thanks for helping. PeerChirp is small, and contributions of every size are
welcome: bug reports, docs fixes, tests, and adapters for more agents.

## Reporting bugs

Open an issue with:

- `peerchirp version` and `peerchirp doctor` output;
- your OS and the agent versions involved;
- `peerchirp messages show <id>` for the message that misbehaved, with anything
  private removed;
- what you expected to happen.

Security issues go through [SECURITY.md](SECURITY.md), not public issues.

## Building and testing

```
go build ./cmd/peerchirp
go vet ./...
go test ./...
```

Go 1.26 or newer. No C compiler is needed. Format with `gofmt`. CI runs the
tests on Linux, macOS and Windows.

## Changes to behavior

- Keep agent-specific code inside its adapter. The daemon must not know
  about any one agent.
- Never add a path that approves, bypasses or widens an agent's permissions.
  See [docs/security.md](docs/security.md).
- Add a test with a fake adapter in `internal/daemon` for any change to
  routing, delivery or limits.
- A capability label changes to `verified` only with a live test. Describe it
  in [docs/testing.md](docs/testing.md): what you ran, with which agent
  versions, and what proved the result. Don't include private data or
  credentials in that description.

## Adding an agent

Read [docs/adapters.md](docs/adapters.md). Start with detection and session
discovery, label everything `experimental`, and promote capabilities as you
test them live.

## Commits and pull requests

Use short, descriptive commit messages (`hermes: bind new sessions from the
start hook`). One topic per pull request. By contributing, you agree that
your contribution is licensed under the [Apache License 2.0](LICENSE).
