# Security policy

PeerChirp carries messages between programs that can run commands on your
computer, so security reports are very welcome.

## Reporting a vulnerability

Please report privately through GitHub: open the repository's **Security**
tab and choose **Report a vulnerability**. Don't open a public issue for a
vulnerability.

Include what an attacker controls (for example the text of a message, a file
an agent reads, or a local process), what they can achieve, and the steps to
reproduce it. You should get a first answer within a week.

## In scope

- A message, or content an agent reads, that leads PeerChirp to approve,
  bypass or widen an agent's permissions or sandbox.
- Spoofing the `from` identity of a message, reaching another user's
  sessions, or reaching sessions outside the `workspaces` limit when one is
  set.
- Access to the daemon without its token, or from another machine.
- Command or argument injection through session ids, options or messages.
- Bypassing the loop and rate limits.
- PeerChirp writing secrets or message content where the docs say it does not.

## Out of scope

- An agent deciding, within the permissions you gave it, to act on a peer's
  request. PeerChirp frames peer messages as untrusted, but each agent's own
  judgment and approval settings decide what it does.
- Attacks that require control of your operating-system account.

## Supported versions

Only the latest release receives fixes.

See [docs/security.md](docs/security.md) for the security model.
