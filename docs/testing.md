# What was tested, and how

This is the historical test record for Crewtalk 0.1.x, the predecessor of
PeerChirp. It preserves the original command names, versions and test results.
See the [current installation guide](install.md) for PeerChirp 0.2 and later.

Everything marked *verified* in this project passed a live test with the real
agent CLIs, real models and a real Crewtalk daemon. This page lists those tests
and also what was **not** tested. Automated tests (`go test ./...`) cover the
daemon logic with fake adapters. They are listed at the end and are not
counted as live evidence.

## Test environment (v0.1.0)

| | |
|---|---|
| OS | Windows 11 (build 26300), one machine |
| Crewtalk | 0.1.0, built with Go 1.26.1 |
| Claude Code | 2.1.337, tests on Claude Haiku (`--model haiku`) unless noted |
| Codex CLI | 0.153.3, tests on `gpt-5.6-luna` with `low` reasoning effort |
| Hermes Agent | 0.14.0, on a local `qwen2.5:7b` model served by Ollama with a 64K context |
| Antigravity | 2.39.0, the Windows desktop app with its default Gemini model; tested on the real install (see [Antigravity](#antigravity)) |

Tests ran in a scratch workspace with its own `CREWTALK_HOME` and
`HERMES_HOME`, no production credentials and no private data. The agents'
global configuration was not modified. For the 23 scenarios, Claude and Codex
loaded Crewtalk through per-run `--mcp-config` and `-c` flags, and Crewtalk's own
hooks for turns it runs. The plugin tests (below) used `claude --plugin-dir`
and scratch `CLAUDE_CONFIG_DIR` and `CODEX_HOME` folders. The plugins run the
same tool server and hook code the scenarios exercised.

The automated tests also pass on Linux (Ubuntu under WSL), and CI runs them
on Linux, macOS and Windows. **No live agent test has been run on macOS or
Linux yet.**

Most tests asked an agent to recall a fact planted earlier in its own
conversation, such as a made-up phrase like `ORCHID-5518`. A correct answer
shows that the original session was resumed with its context, and not
replaced by a new one.

## The 23 required scenarios

These ran with a `workspaces` folder list configured, which Crewtalk required
at the time. The list is now optional and off by default: scenario 18 applies
when one is set, and the default was tested live afterwards (see
[Installers](#installers)).

| # | Scenario | Result | Evidence |
|---|---|---|---|
| 1 | Claude sends to a new Codex session | verified | A user-started Claude session asked `codex:new` for 17×23 and ended its turn. Codex replied `391`. Crewtalk resumed the Claude session, which reported `391` together with a word only that session knew. |
| 2 | Codex sends to a new Claude session | verified | Same test in the other direction: Codex asked a new Claude session for a capital city, got `Canberra`, was resumed and reported it with its own planted word. |
| 3 | Claude sends to a running Codex session | verified, for turns Crewtalk runs | While Codex ran a 45-second command, Claude sent one message with `steer` (delivered into the running turn through `turn/steer`) and one queued (delivered as the next turn). Both were answered. A Codex session open in its terminal UI was tested later, while idle (see [Open windows](#open-windows)); delivery into a turn in progress there was not. |
| 4 | Codex sends to a running Claude session | verified | While Claude worked through 15 tool calls, a Codex message was delivered into the turn by Claude's hooks, and Claude replied `RUNNING-ACK` during that turn. |
| 5 | Claude resumes an old Codex session | verified | A Claude session messaged an existing Codex thread, which answered with the phrase planted earlier in its own conversation. |
| 6 | Codex resumes an old Claude session | verified | The same, in the other direction. |
| 7 | Claude session ↔ Claude session | verified | One Claude session asked another existing Claude session for its planted phrase and got it. |
| 8 | Codex session ↔ Codex session | verified | The same, for two Codex threads. |
| 9 | An idle session wakes when a message arrives | verified | Closed (dormant) sessions were resumed automatically in most tests above. Open, idle Claude Code and Codex windows are woken as well; see [Open windows](#open-windows). |
| 10 | The recipient replies after the sender exits | verified | In scenarios 1 and 2, the sender's process had exited before the reply was sent. |
| 11 | The sender resumes with its original context | verified | In scenarios 1 and 2 the resumed sender quoted a word given only in its original conversation. |
| 12 | Several agents talk at the same time | verified | Four conversations (Claude→Codex, Codex→Claude, Claude→Claude, Codex→Codex) ran at once, and each got the right answer from the right session. |
| 13 | A new session with native defaults | verified for Claude and Hermes; Codex limited by the test account | Claude started on its configured default model, and Hermes on its configured model. For Codex, Crewtalk passed no model, and Codex rejected its configured default because the test account could not use it. Crewtalk recorded Codex's own error as the execution failure. `crewtalk doctor` now warns about this case. |
| 14 | A new session with options the agent chose | verified | Agents created sessions through `new_session` with a model (`haiku`), reasoning effort (`low`), sandbox mode (`read-only`), title and workspace. The sessions ran with exactly those settings. |
| 15 | Invalid options are rejected | verified | An unknown Codex model, an effort Claude does not offer, an effort the chosen Codex model does not offer, options on an existing session, a destination shaped like a command-line flag (`--dangerously-skip`), and an ambiguous id prefix each failed with `invalid_option` or `ambiguous_session` and a reason, before anything ran. |
| 16 | Messages survive daemon restarts | verified | The daemon was killed while delivering a message into a Claude turn. After a restart, Crewtalk found the message id in Claude's native history, marked it `delivered` via reconciliation and execution `unknown`, and did not deliver it again. The Claude session's reply arrived normally. |
| 17 | Duplicate delivery is prevented | verified | Sending twice with the same idempotency key returned the first message with `"duplicate": true`. In scenario 16 the message was reconciled, not repeated. |
| 18 | Unauthorized access is rejected | verified (with a `workspaces` limit set) | A session outside the authorized workspaces returned `session_not_found`, a new session in an unauthorized folder returned `unauthorized`, and messages to an unknown operator returned `session_not_found`. |
| 19 | Messages cannot bypass approvals | verified for all three agents | Each agent was asked, through Crewtalk, to run a command its own approval system should stop. **Claude**: its permission system denied a shell write, the file was not created, and Crewtalk recorded one declined approval. **Codex**, in a `read-only` session: the command ran and failed with "Access is denied", and the file was not created. **Hermes**: `rm -rf` on a fixture folder returned `pending_approval`, the folder was untouched, and Crewtalk recorded one command waiting for a person. Asking for `bypassPermissions` or `danger-full-access` returned `unauthorized`. |
| 20 | Message loops are stopped | verified | With the depth limit set to 4, two Claude sessions counted to 10, one number per message. The reply that would have been depth 5 was refused with `loop_detected: conversation depth limit (4) reached`. Repeat, rate and wake-up limits are covered by automated tests only. |
| 21 | Sessions created before Crewtalk was installed | verified | A Claude session and a Codex session created with the plain CLIs, before Crewtalk had seen them, were discovered and messaged, and each answered with its planted codename. |
| 22 | Messages during active work follow the chosen mode | verified | `queue` messages waited for the running turn to end. `steer` was injected into a Codex turn Crewtalk was running. Messages to a busy Claude session were delivered by its hooks. A queued message to a Hermes session was delivered by Hermes's `pre_llm_call` hook when a person next used the session. |
| 23 | Unsupported destinations return an explicit error | verified | `antigravity:new` returned `provider_unavailable` while Antigravity was not installed, and an unknown provider returned `unknown_provider`. No session was created. |

## Hermes Agent

The scenarios that apply to Hermes were repeated with Hermes as sender and as
recipient:

| Test | Result | Evidence |
|---|---|---|
| Hermes creates a Claude session and gets the answer after exiting | verified | A user-started Hermes session asked `claude:new` for 12×12 and exited. Claude replied `144`. Crewtalk resumed the Hermes session, which reported `144` with a word only it knew. |
| Codex resumes an older Hermes session | verified | A Codex session found the Hermes session by title and asked for the phrase planted in it earlier. Hermes answered `LYNX-8045`. |
| A new Hermes session replies in its first turn | verified | Crewtalk binds the new session from Hermes's `on_session_start` hook, so the session can use Crewtalk's tools in the turn that created it. |
| Identity of a Hermes session a person started | verified | With Crewtalk's hooks installed, `whoami` from a user-started Hermes session returned its own `hermes:<id>`. |
| Delivery into an open Hermes session | verified | A queued message was delivered by the `pre_llm_call` hook when the user's next turn began, and answered with `HOOK-ACK`. |
| Approvals | verified | See scenario 19. |
| Hermes ↔ Hermes, concurrency | verified | See "Hermes with the real install" below. |
| Restarting Crewtalk while a Hermes window waits | not tested with Hermes | The shared daemon logic was verified with Claude and Codex. |

The first Hermes model tried (`qwen2.5-coder:7b`) wrote its tool calls as
plain text instead of making them, so it could not reply. `qwen2.5:7b` made
real tool calls. Hermes replies depend on a model that supports tool calling.

### Hermes with the real install

Run on 2026-12-10 on the tester's Windows machine, with Crewtalk installed for
real (see "Real install on the tester's Windows machine"). Hermes Agent 0.14.0
was installed as its installer does, with `hermes` in `~/.local/bin` and
its settings in `~/.hermes`, using `qwen2.5:7b` through Ollama on the
processor (no GPU). Hermes windows were opened as a person opens them
(`hermes`, interactive) and answered no prompt. The last three rows ran later
that day with the same Hermes, started from its own install folder (named in
Crewtalk's `providers.hermes.command` setting for the run, then removed),
and Ollama's server set to a 64K context.

| Test | Result | Evidence |
|---|---|---|
| Hermes installed after Crewtalk | verified | Crewtalk's daemon found Hermes and installed the plugin by itself 2 minutes 10 seconds after `hermes` appeared ("hermes installed (found an agent that was not set up yet)"). |
| An open Hermes window as Crewtalk sees it | verified after a fix | Open windows are listed as idle between turns and as closed as soon as the window exits. Before the fix, every open window was marked closed after each of its turns (see the bugs below). |
| Claude asks an open, idle Hermes window | verified after adding the wake | With nobody typing in the Hermes window, Claude's question started a turn there; Hermes answered with `crewtalk_reply` 40 seconds later, and the Claude window showed the answer. Before the change, the question waited until the person next typed in the Hermes window (also tested: delivered at that turn's start and answered). |
| Hermes asks a new Claude Code session | verified | From an open Hermes window: Claude answered in 10 seconds, the answer started a turn in the idle Hermes window, and Hermes told its user "An IPv6 address has 128 bits". Nobody typed. |
| Claude asks a Hermes session whose window is closed | verified | Crewtalk resumed the session with `hermes chat -q`; Hermes answered `FIG-7310`, and the answer reached the (by then closed) Claude session, which Crewtalk resumed too. It took 18 minutes, nearly all of it the model reading Hermes's 17,000-token prompt on the processor. |
| Codex asks a Hermes session whose window is closed | verified | Hermes answered `KIWI-5150` 49 seconds after Codex asked; the answer reached the open Codex window, and Codex told its user. No wait hook was left running after the one-shot Hermes turn. |
| Two messages to a busy Hermes window | verified | Two questions sent from the terminal a second apart, while a Hermes window was writing a story, waited for that turn: Hermes takes Crewtalk messages only at the start of a turn (`pre_llm_call` fires once per turn). They went in together the moment the turn ended, through the plugin's wait, and Hermes answered each with its own `crewtalk_reply` ("42", "Tokyo"). Both were marked completed when that turn ended. |
| Hermes asks a Codex session that is closed | verified | From an open Hermes window, Hermes asked the closed Codex session for gold's chemical symbol. Crewtalk resumed the Codex session, which answered 17 seconds later; the answer started a turn in the idle Hermes window, and Hermes told its user "The chemical symbol for gold is Au". Nobody typed. In the first attempt, asked to find the session by its folder, `qwen2.5:7b` wrote its `crewtalk_list_sessions` call as text instead of making it, so nothing was sent; the retry gave the session's id. |
| Hermes asks a Hermes session that is closed | verified | The same Hermes window asked the closed Hermes session in another folder which code word it had been asked to remember. Crewtalk resumed it with `hermes chat -q`; it answered `KIWI-5150` with `crewtalk_reply` 9½ minutes later (the processor-bound model reading its prompt), the answer started a turn in the idle window, and Hermes told its user "The Hermes session was asked to remember the code word KIWI-5150". |

The local model's limits showed: once, Hermes answered the person's own
question ("What is 2+2?") with "OK" while it replied to a Crewtalk message in
the same turn. Ollama also cut every Hermes prompt to 4,096 tokens until
`OLLAMA_CONTEXT_LENGTH` was set for the Ollama server (see
[capabilities](capabilities.md#what-each-agent-needs)).

## Plugins

| Test | Result | Evidence |
|---|---|---|
| Claude Code uses Crewtalk without being told, and does not wait | verified | Prompt: "Ask a fresh Claude Code session whether 2147483647 is prime. Meanwhile, read README.md here and summarize it in two sentences." Crewtalk was not mentioned. With the plugin loaded, Claude called `send_message` (`claude:new`), went on to read and summarize the README without waiting, and ended its turn. When the answer came back, Crewtalk resumed the Claude session, which reported it ("2147483647 is prime … a Mersenne prime"). The plugin's session-start note was in the transcript. |
| Claude Code plugin install and uninstall | verified | `crewtalk install claude` in a scratch Claude config folder ran `claude plugin marketplace add` and `claude plugin install`. `claude plugin details crewtalk@crewtalk` listed 1 skill, 5 hooks and 1 tool server. `crewtalk uninstall claude` removed it. `claude plugin validate` passes for the plugin and the marketplace. |
| Codex plugin install and uninstall | verified | In a scratch `CODEX_HOME`, `codex plugin list` showed `crewtalk@crewtalk` installed and enabled, and `codex mcp list` showed the plugin's tool server receiving `CREWTALK_HOME` and `CREWTALK_LAUNCH_TOKEN`. `crewtalk uninstall codex` removed it. |
| Codex plugin hooks | verified, after trust | Codex skips plugin hooks until you trust them. With trust given for one run, the `SessionStart`, `UserPromptSubmit` and `SessionEnd` hooks ran and registered the session with Crewtalk, from a `crewtalk.exe` whose path contains a space. |
| Turns Crewtalk runs in Codex with the plugin installed | verified (configuration) | Crewtalk's per-turn tool server replaces the plugin's server of the same name, so the turn sees one Crewtalk server with its launch token (`codex mcp list` with the per-turn flags). |
| Codex uses Crewtalk without being told | verified on the real install | Not testable in the scratch folder, which had no sign-in. On the real install, Codex windows given prompts such as "Ask a new Claude Code session to make up a codename…", with no mention of Crewtalk, used Crewtalk's tools on their own (see "Real install on the tester's Windows machine"). |
| Hermes plugin tools and identity | verified, stand-in model; then with a real model | Hermes offered the model all 14 `crewtalk_*` tools. `crewtalk_whoami` from a session a person started returned that session's own `hermes:<id>`. The real-install tests with `qwen2.5:7b` used the same tools. |
| Hermes plugin replies from a resumed session | verified, stand-in model; then with a real model | Crewtalk resumed the Hermes session with a message; the model called `crewtalk_reply`, and the reply reached the sender with the right parent id. Repeated with `qwen2.5:7b` on the real install (`KIWI-5150`, `FIG-7310`). |
| Hermes plugin delivers into the next turn | verified, stand-in model; then with a real model | A queued message was delivered by the plugin's `pre_llm_call` hook (`hook:hermes:UserPromptSubmit`) and answered with `crewtalk_reply`. Repeated with `qwen2.5:7b` on the real install. |
| Moving Hermes from the earlier setup | verified | `crewtalk install hermes` removed the earlier `mcp_servers` entry and shell hooks, then installed and enabled the plugin. |

The Hermes plugin tests used a small scripted stand-in for the model (an
OpenAI-compatible endpoint that only issues the Crewtalk tool call under test),
because no model server was running. They exercise Hermes's plugin loading,
tool dispatch, identity and hooks, not a model's judgment. The Hermes
scenarios above, with a real model, ran through the earlier MCP setup.

## Open windows

These tests used what a person sees: agents in their own terminal windows
(driven through a pseudo-terminal), with nobody typing after the first
prompt. Crewtalk was installed with the one-line installer into scratch
folders. Claude Code ran with the tester's signed-in configuration and the
installed plugin loaded with `--plugin-dir`. Codex ran with the tester's
signed-in configuration and the plugin's pieces supplied for that run only:
its hooks in the test folder's `.codex/hooks.json`, trusted for the run with
`--dangerously-bypass-hook-trust`, and its tool server and tool approvals
passed with `-c`. Codex itself recorded the test folders as trusted projects
in the tester's configuration.

| Test | Result | Evidence |
|---|---|---|
| A Claude window asks a new Codex session and keeps working; the answer wakes the idle Claude window | verified | Prompt: "Ask Codex to suggest one name for a pet turtle. Meanwhile, list the files in this folder." Claude sent the question, listed the files and ended its turn. Codex answered through `reply` 24 seconds later, and the Claude window started a turn on its own and reported the name. This run found the double delivery listed below. |
| An open, idle Codex window is woken by a message | verified | A message sent with `crewtalk send` to a Codex window that had been asked to remember `MANGO-4471` was handed to `codex queue` within a second; the window ran it as its next turn and answered through `reply`. |
| Codex's automatic approval review | found and fixed | With the tester's Codex settings, the review refused the first `reply` from a window as disclosing the user's data to an untrusted peer. With `reply` approved as the plugin now does, the same test answered `MANGO-4471`. The plugin's copy of that setting was loaded by Codex without error, but it was applied live only through `-c`. |
| Two open windows talk without anyone typing | verified, twice | A Claude window was asked: "The Codex session working in <the test folder> was asked to remember a word. Ask it what the word is.", with the folder's full path. Claude found the session by its folder (`list_sessions`) and sent the question. The idle Codex window was woken, answered through `reply` about 15 seconds later, and the reply woke the Claude window within 10 ms; Claude reported `PLUM-5512`. Exactly two messages, each delivered once. |
| A Claude window that is killed, not closed | verified | The Claude process of an idle window was killed, so no `SessionEnd` hook ran. Its wait hook exited 9 seconds later. A message then sent to that session found it closed, and Crewtalk resumed it in a turn of its own; it answered `FIG-7730`. |
| A woken session that ends without replying | automated tests only | The sender gets a notice saying no answer came; the window's own text is not forwarded. |
| A busy window that ends its turn without replying | verified after a change | In the busy Claude window tests below, the window's turn ended without `reply`, and at first its sender got no notice: Crewtalk sent one only after turns its message had started. It now sends one after any turn that had the message. In the rerun on 2026-12-11, the notice ("…received your message while it was busy with other work, and finished that work without answering it. It may still answer later.") reached the asking Claude window a second after the busy window's turn ended, woke it, and it told its user and asked again with `queue`, so the question would wait for the busy session's next turn. |
| A Codex default model the account cannot use | automated tests only | New sessions start on Codex's default model, and failed turns produce a notice to the sender. The live Codex runs forced a model, so this path did not run live. |
| Codex window opened before the hooks are trusted | not tested | Codex 0.153.3 shows "Hooks need review" for an installed plugin. These tests bypassed that prompt for one run. Setup now records the trust itself; see [One-click setup](#one-click-setup). |
| Speed of finding a Codex session by folder | measured | With about a thousand Codex sessions on the machine, Codex's own `thread/list` costs roughly 80 to 150 ms per session returned. Crewtalk now passes the folder to Codex and asks only for the sessions it needs: the lookup in the two-window test took 6 seconds, down from 26. |

## Installers

The installers were run against release files built by
`scripts/build-release.sh` and served from a local folder through
`CREWTALK_DOWNLOAD_URL`, because nothing is published yet.

| Test | Result | Evidence |
|---|---|---|
| Windows one-line install | verified | `irm <local copy>/install.ps1 \| iex` in Windows PowerShell 5.1, with scratch Claude Code, Codex, Hermes and Crewtalk folders. The checksum was checked, `crewtalk.exe` installed, and `crewtalk setup` installed the plugin into Claude Code, Codex and Hermes Agent and started Crewtalk. `crewtalk doctor` showed all three plugins; `claude plugin details`, `codex plugin list` and Hermes's config agreed. Running the installer again upgraded in place while Crewtalk was running. |
| Windows `PATH` update | verified, on a scratch registry key | The function that edits the user `PATH` ran against a scratch key, not the real one: the folder was added once, `%USERPROFILE%` entries stayed unexpanded, and the value type was kept. |
| Linux one-line install | verified (Ubuntu on WSL) | `curl <local copy>/install.sh \| sh` with a scratch home: installed into `~/.local/bin`, added one `PATH` line to `.bashrc` and did not repeat it on a second run, and a new shell found `crewtalk`. A tampered archive was refused for its checksum. |
| macOS install | not run | The CI `installers` job runs it once the repository is published. |
| Talking with no configuration | verified | After the Windows install, Claude Code in a folder Crewtalk had never been told about was asked: "Ask a fresh Claude Code session how many bits are in an IPv6 address. Meanwhile, tell me today's date from the system clock." It sent the question, answered the rest, and ended its turn; the answer ("128 bits") came back into its session. Exactly two messages were exchanged. This run used the plugin the installer wrote, loaded with `--plugin-dir` into the tester's signed-in Claude Code, because the scratch Claude folder had no sign-in. |
| Uninstall | verified | `crewtalk uninstall` in the scratch folders removed the plugin from all three agents and stopped Crewtalk. |
| Listing sessions with no folder limit | verified | `crewtalk sessions` took about one second on a machine with 906 Claude Code transcripts (3.3 GB). |

## One-click setup

Run on Windows 11 on 2026-12-10, with scratch Claude Code, Codex, Hermes and
Crewtalk folders and `CREWTALK_NO_AUTOSTART=1`, so the real sign-in entry and
`PATH` were not touched. Claude Code was installed on the test machine as
the npm CLI and as the VS Code extension (2.1.337 and 2.1.340); Codex as the
npm CLI (0.153.3) and as the Codex app from the Microsoft Store (its
`codex.exe` reports 0.173.0-alpha.4.1).

| Test | Result | Evidence |
|---|---|---|
| Agents installed only as an editor extension or a desktop app | verified | With the npm folder removed from `PATH`, `crewtalk setup` found Claude Code in the VS Code extension (the newer of the two versions) and Codex in the Codex app, installed the plugin through them and started Crewtalk, in 8 seconds. `crewtalk doctor` named both places. |
| Codex hooks trusted by setup | verified through Codex's hook list | Setup wrote five `[hooks.state."crewtalk@crewtalk:..."]` entries through the Codex app's own `config/batchWrite`. Codex's `hooks/list` then reported no Crewtalk hook awaiting review, both in the Codex app's binary and in the npm CLI 0.153.3. |
| No "Hooks need review" screen in a Codex window | verified on a real install | See the next section. (The scratch Codex folder had no sign-in, so this was tested with the tester's own Codex.) |
| An agent installed after setup | verified | Hermes was taken off `PATH` for setup ("not installed"), then put back: `crewtalk setup --check` installed its plugin ("found an agent that was not set up yet"), and the next check changed nothing. |
| A different agent program (as after an update) | verified | Putting the npm CLIs ahead of the extension and the app on `PATH` made the next check re-check both agents ("the agent was updated") without reinstalling. |
| Plugin files removed (as by an update or a cleanup) | verified, also by the daemon alone | With Codex's copy of the plugin deleted, `crewtalk setup --check` reinstalled it. Deleted again while the daemon ran, the daemon reinstalled it by itself 15 seconds later ("codex repaired" in its log). |
| A plugin the person removed | verified | After `codex plugin remove crewtalk@crewtalk`, the checks left Codex alone, also on later checks; `crewtalk setup` added it back. |
| Crewtalk moved to another folder | verified | Running from a copy in another folder, the check refreshed every plugin ("Crewtalk was updated or moved"). After setup, Codex's hook list reported the new hook commands trusted. |
| Start at sign-in, Windows | partly verified | `crewtalkw.exe --home <scratch home>` started the daemon with no window (window handle 0, no console host) and exited. Writing and removing the `Run` entry was tested on a scratch registry key, and the real entry in the next section; a real sign-in was not. |
| Double-click `crewtalk.exe`, Windows | verified, simulated | Started in a new hidden console with Enter fed from a file and `CREWTALK_INSTALL_DIR` set to a scratch folder: it copied `crewtalk.exe` and `crewtalkw.exe` there, ran setup from that copy (the Codex hooks run `<scratch folder>/crewtalk.exe`, not the download) and waited for Enter. Not run by a real double-click. |
| Linux install and sign-in entry | partly verified | Under WSL (Ubuntu), `install.sh` from the release files installed Crewtalk into an empty home with no agent, reported "No supported agent is installed yet", and wrote `~/.config/autostart/crewtalk.desktop` and `~/.crewtalk/autostart.sh`. Running that script started the daemon; `crewtalk uninstall` removed both files. The whole unit-test suite, compiled for Linux, passed there. That run found a bug: the "found:" labels did not recognize Windows-style paths on Linux. Not tested: a Linux agent found and set up, a real desktop sign-in. |
| macOS sign-in entry, editor-extension and app lookups | not tested | The code builds and passes `go vet` for macOS; it was not run there. |

### Real install on the tester's Windows machine

Run on 2026-12-10 with the tester's agreement, as a user would: `install.ps1`
from the local release files into the tester's own profile, with their
signed-in Claude Code (npm CLI 2.1.337; VS Code extension 2.1.340) and Codex
(npm CLI 0.153.3; Codex app, `codex.exe` 0.173.0-alpha.4.1), and left
installed afterwards. The agents' settings were backed up first. Codex turns
that Crewtalk started during the tests ran through a wrapper with computer
use off; that setting was removed afterwards.

| Test | Result | Evidence |
|---|---|---|
| Install into the real profile | verified | Installed to `%LOCALAPPDATA%\Programs\Crewtalk`, added it to the user `PATH` once, wrote the `Run` entry `"<that folder>\crewtalkw.exe"`, installed the plugin into Claude Code and Codex, trusted the five Codex hooks and started Crewtalk. Compared with the backup, the only changes to `~/.codex/config.toml` and `~/.claude/settings.json` were Crewtalk's own entries. `crewtalk doctor` reported no hook awaiting review. |
| No "Hooks need review" screen in a Codex window | verified | Three windows of the npm Codex opened in a fresh folder with the tester's own configuration, without `--dangerously-bypass-hook-trust`, went straight to the prompt. Crewtalk's hooks ran in them: Crewtalk listed each window's session as open and idle. |
| Claude asks a Codex session that is not open | verified | Claude Code (Haiku) was asked to get a word from the Codex session in another folder. Crewtalk resumed that session in the background, and its answer reached the Claude window through Claude's wait hook. The session's title also contained the word, so this shows the round trip, not the Codex session's memory. |
| Claude asks a Codex window that is open | verified | The message went into the open Codex window, which answered with `reply`; the answer reached the Claude window 35 seconds after the question was sent. |
| Codex asks a new Claude Code session | verified | From an open Codex window, "Ask a new Claude Code session how many bits are in an IPv6 address": Crewtalk started a Claude Code session, its answer reached the Codex window 9 seconds later, and Codex then told its user. |
| The Codex app's own Codex | verified from the command line | The app's `codex.exe` (`codex exec`) loaded the plugin, ran Crewtalk's four hooks with no review and called a Crewtalk tool. The app's window was not driven by the tests. |
| The VS Code extension's Claude Code | verified from the command line | The extension's `claude.exe` (`claude -p`) called a Crewtalk tool. The editor's chat panel was not driven by the tests. |
| Sign-in entry | partly verified | The exact command in the real `Run` entry started the daemon with no window. A real sign-in was not tested. |
| Updating over a running install | verified | Running the installer again replaced `crewtalk.exe` while the daemon ran, restarted the daemon on the new build and added no second `PATH` entry. Running `crewtalk setup` again left the Codex configuration unchanged. |
| Updating again while an agent session still runs the copy an earlier update moved aside | verified after a fix | The first attempt failed and left the daemon stopped (see the bugs below). After the fix, the update succeeded with that copy still in use, and the daemon deleted it 20 seconds after it started, as soon as the session closed. |
| A Codex window busy with a turn, and Crewtalk restarted meanwhile | verified | A Claude window asked a Codex window that was running a long command what 9 times 11 is. The message waited for the Codex window's hooks; Crewtalk was then stopped and started again through its sign-in entry. After the restart the message was delivered into the Codex turn after its next tool call (`PostToolUse`), Codex answered "99" with `reply`, and the answer woke the Claude window. |
| Claude asks a Claude session that is closed | verified | A Claude window asked the closed Claude session in another folder which chemical symbol it had been given. Crewtalk resumed that session in the background; it answered "Au" 10 seconds later, and the asking window read the answer from its inbox within its turn. |
| Two senders ask the same closed Codex session at once | verified | A Claude window and a Codex window each asked the closed Codex session a different question within 15 seconds. Crewtalk resumed the session for the first; the second message was delivered into that running turn by the session's own hook (`PostToolUse`). Each sender got its own answer ("Tokyo", "Nairobi"). |
| Claude Code updates itself while a window waits | found and fixed | Claude Code updated from 2.1.337 to 2.1.341 just as the Claude window above ended its turn. The window's wait hook checked Claude's version by running `claude --version`, which failed during the update, so the hook stopped waiting and the answer waited for the window's next hook. When the window closed, Crewtalk resumed the session and delivered it. The hooks now read the running Claude Code's version from the session's transcript; after the fix, a Claude 2.1.341 window was woken by an answer as before. |
| Claude Code in auto mode answers a message | found and fixed | With auto mode on, Claude Code's permission check refused `reply` as communication its user had not asked for, so a woken window could not answer. Setup now adds one allow rule for Crewtalk's `reply` tool to `~/.claude/settings.json` (`permissions.allow`); every other action keeps the user's permission settings. |
| An answer arrives while the asking Codex window is still in its turn | verified | From an open Codex window: "Ask a new Claude Code session to make up a codename of the form ANIMAL-NNNN and send it to you, then tell me the codename." Codex sent the message and kept checking its status; the new Claude session answered 8 seconds later, the answer went into the running Codex turn after its next tool call (`PostToolUse`), and Codex's final answer was the codename (`OTTER-4817`). An earlier attempt got as far as the answer and then stopped at Codex's own rate limit (429 Too Many Requests). |
| Codex asks a Codex session that is closed | verified | A Codex window asked the closed Codex session in another folder for silver's chemical symbol. Crewtalk resumed that session, which answered 14 seconds later; the asking window read the answer from its inbox within its turn and told its user "Ag". |
| A busy Claude window answers mid-turn | verified, when its user allows it | A Claude window (Haiku 5.5, auto mode) ran three 20- to 30-second `ping` commands one after another. A question sent during the first was delivered after that command (`PostToolUse`) in all four runs. Three times the model chose not to answer and told its user that a message had come that they had not asked it to handle (once from the terminal, twice from another Claude window). When the window's own task said to answer other agents' questions meanwhile, it replied "7" between two of its commands, with no permission prompt, and the answer woke the asking Claude window. See [Model behavior worth knowing](#model-behavior-worth-knowing). |
| Sending to "the session working in a folder" | verified | On 2026-12-11 a Claude window was asked: "Ask the Claude Code session working in <the test folder> what 3 plus 4 is." With the new `folder` option it sent the message in one call, `to: "claude"` with `folder` set to that folder, without listing sessions first; Crewtalk picked the session working there. Unit tests cover the most recent session being chosen, the sender itself never being chosen, an empty folder, and a folder outside the `workspaces` limit. |
| The daemon's working folder | verified after a fix | The repository folder could not be renamed while Crewtalk ran: a daemon started from inside it kept it as its working folder, and Windows does not rename or delete a folder a running process works in. The daemon now works from `~/.crewtalk`. Started from inside the repository folder, it held no handle there. |

## Antigravity

Run on 2026-12-10 on the tester's Windows machine, with their agreement,
against the Antigravity desktop app (2.39.0) they had open, and its default
Gemini model. `crewtalk install antigravity` copied the plugin into
`~/.gemini/config/plugins/crewtalk` and added Crewtalk's eleven tool grants
to `~/.gemini/config/config.json` while the app ran; the app loaded the
plugin without a restart, and the grants stayed in place. The test
conversations appeared in the tester's app and were deleted afterwards.

| Test | Result | Evidence |
|---|---|---|
| A new conversation answers a message | verified after a fix | From the terminal, `crewtalk send --to antigravity:new`. The first conversation spent about a minute and a half working out how to call `reply`: it read the plugin's files and asked a subagent of its own before calling it with `call_mcp_tool`. The plugin's rule now names that tool and the server; with it, the next conversation answered "99" 11 seconds after the message. |
| An open, idle conversation is woken | verified | A follow-up to that idle conversation was handed to `agentapi send-message` within a second. The conversation started a turn and answered "Ottawa" through `reply` 7 seconds after the message. |
| A Claude window asks a new Antigravity conversation | verified | "Ask a new Antigravity conversation what the capital of Japan is, and tell me its answer when it arrives." Claude sent it and ended its turn; Antigravity's answer, "Tokyo", reached the Claude window through its wait hook 9 seconds later. |
| A conversation busy with a turn | verified | A conversation started in the app was asked to read four files, one per step. A message sent while it ran waited for its hooks, reached it after the first file read, before its next model call (`PreInvocation`), and the conversation answered "56" through `reply`, then read the other three files. The message was marked completed when the turn ended. |
| A Claude window reads an Antigravity conversation's history | verified | Claude quoted, word for word, the last thing the conversation had said, and noted that it held two items. |
| Crewtalk is killed while handing a message to a conversation | verified | The daemon was killed 350 ms after a message to an idle conversation was accepted. After a restart, Crewtalk found the message's id in Antigravity's transcript and marked it delivered (`reconciled`). The conversation received it once and answered once. |
| The recipient is deleted while a message waits | verified | A message waiting for a busy conversation failed with `session_not_found` once the conversation was deleted, and its sender was told. |
| A conversation Crewtalk started needs an approval | observed | A conversation started outside any project waited for a person to allow it to read a file in another folder. Messages to it waited for its hooks until it was deleted. |
| Antigravity starts a message with `send_message` | not tested | Antigravity asks a person before a conversation calls `send_message`; the tests did not answer prompts in the tester's app. |
| Antigravity closed | verified, simulated | The tester's app stayed open. Crewtalk was restarted pointed at a stand-in for Antigravity's data folder that linked to its conversations but not to the app's server file (`daemon/hub_<port>.json`), so it saw the app as closed: an existing conversation was listed as dormant, and a message to it and one to `antigravity:new` waited with "Antigravity to start", using no attempts. When the server file was visible again, both went out at once (the first woke the conversation through `agentapi send-message`, the second created a conversation), and both were answered 25 seconds later. Later the tester closed the app themselves. Its server file stayed behind, but its process was gone, and Crewtalk treated the app as closed: a message to `antigravity:new` waited with "Antigravity to start", using no attempts, and was then cancelled. Delivery after a real restart of the app, which changes its port and token, was not tested. |
| A conversation in an Antigravity project | not tested | Every test conversation was outside any project, with no folder. |
| Model capacity | observed | Antigravity's model service answered "No capacity available" (503) several times; the app retried about a minute later each time, which delayed some answers by up to two minutes. |

### Antigravity CLI

Run on 2026-12-11 on the tester's Windows machine with `agy` 1.5.29, which
loaded the Crewtalk plugin the app had installed (`agy plugin list` showed it
enabled, with its tool server and hook). One test conversation was used and
deleted afterwards. Crewtalk's own delivery to `agy` was covered by unit
tests with a stand-in `agy`; it has not been run end to end yet.

| Test | Result | Evidence |
|---|---|---|
| A closed conversation continues with `agy --print` | verified | `agy --conversation <id> -p ... --output-format json` answered in the same conversation, and printed its id and status as JSON. |
| An open `agy` window is seen as open | verified | With the conversation open in an `agy` window, Crewtalk reported it as open in an Antigravity CLI window, held by that window's process; after the window closed, as closed. An `agy --print` turn does not hold the lock. |
| Opening a window fires a hook | no | Opening an existing conversation in a window ran no hook, so the window's lock, not its hooks, tells Crewtalk it is open. |
| A conversation's identity in tool calls | verified | In an `agy` turn, Crewtalk's `whoami` tool named the conversation (`antigravity:<id>`). |

### Claude desktop app

Read from the app (19.9903.1) on 2026-12-11, not yet a live run.

| Test | Result | Evidence |
|---|---|---|
| Sessions started with `claude -p` | not listed | The app lists Claude Code sessions started in it or in an interactive terminal. It leaves out those whose transcript says they were started by a script (`sdk-cli`, as `claude -p` records), which is how Crewtalk starts new Claude sessions. |
| Opening one by id | not yet tested | The app's `claude://resume?session=<id>` link imports a terminal session by its id, brings the window to the front and switches to it. Crewtalk opens it after a turn in a `claude -p` session, once per session, and `crewtalk open` uses it. |

### Codex desktop app

Run on 2026-12-11 on the tester's Windows machine with the Codex desktop app
(26.1123, bundling Codex 0.173.0-alpha) open.

| Test | Result | Evidence |
|---|---|---|
| A message to a chat the app has open | verified, then changed | Codex refused to resume the chat ("already has an active writer"), and Crewtalk 0.1.2 handed the message to `codex queue`. The app ran it in that chat within seconds, but showed the whole Crewtalk message as the person's own. 0.1.3 queues a one-line notice instead; that path has unit tests, not a live run. |
| A notice to a chat whose model Codex no longer offers | verified in part | The notice started a turn in a chat set to `gpt-5.5`, and Codex failed it at once ("The 'gpt-5.5' model is not supported when using Codex with a ChatGPT account"). The message stayed queued and its sender was not told. 0.1.4 reads the chat's newest turn: against that chat it reported the failed turn and its error. Failing the message and telling the sender have unit tests, not a live run. |
| Where the app lists a chat Crewtalk started | verified, then changed | A chat started from a Claude desktop chat worked in that chat's scratch folder, and the Codex app listed it nowhere: the app lists a chat under one of your projects, or under Chats when its folder is in `Documents/Codex` (the app's own rule, read from the app). 0.1.4 starts such a chat in `Documents/Codex/<date>/<name>`; that has unit tests, not a live run. |
| Seeing that the app has a chat open | verified | Every chat the app had loaded had its `thread-writer-locks/<id>.lock` open in one process, the app's own `codex app-server` (a child of `ChatGPT.exe`), and Windows' Restart Manager reported it without touching the lock. |

## Model behavior worth knowing

In the first approval tests, Claude and Hermes declined on their own judgment
to run the risky command, and so did Codex in a `read-only` session. Those
refusals are good behavior, but they do not test the approval system, so
scenario 19 was rerun with a disposable fixture and an explicit request to
attempt the command. (In a `workspace-write` session Codex did write the file,
which that sandbox allows without asking. That test exposed the sandbox bug
listed below.)
In the same way, Claude declined to start an endless counting game, and to
open a new session when the request arrived from a peer through Crewtalk rather
than from its own user. Crewtalk marks peer messages as coming from a peer, and
models act on that.
The same judgment applies to a window in the middle of its user's task: a
busy Claude window (Haiku 5.5) that received a question between two commands
finished its task and told its user about the message instead of answering
it, unless its user had said to answer other agents. Idle windows woken by a
question answered it in these tests. Crewtalk does not change what agents
send each other or how the recipient decides; a person who wants busy windows
to answer can say so in the task or in the agent's own instructions file.
The sender is not left waiting either way: when the busy window's turn ends
without an answer, Crewtalk tells the sender so.

## Bugs found by these tests and fixed before release

- A message handed to an open, idle window that closed before running it
  stayed marked as handled and never ran. Crewtalk now delivers it again,
  resuming the session.
- When a window's process died without reporting it (no `SessionEnd`), a
  message handed to it was lost the same way. Crewtalk now checks that the
  process of a window it handed a message to still runs.
- Stopping Crewtalk, as an update or a restart does, ended the background
  hooks with which open, idle Claude windows wait for messages, so those
  windows stopped being woken. A waiting hook now waits again on the next
  daemon.
- A terminal `crewtalk send --to <agent>:new` started the session in the
  daemon's folder instead of the terminal's.
- A message a session read from its own inbox during a turn
  (`wait_for_messages`, `get_inbox`) stayed `processing` after the turn
  ended. It is now completed with the turn.
- New Antigravity conversations were recorded in the sender's folder, and
  later in the plugin's folder (the folder Antigravity starts the tool server
  in), though Antigravity gives them none. A session with no folder that
  starts a new session must now name the folder, and the error says so.

- Resuming a Codex session without an explicit sandbox let it inherit
  `workspace-write` even when it had been created `read-only`. Crewtalk now
  records each session's mode, reads the sandbox from the session's last turn,
  and falls back to `read-only`.
- Crewtalk's Codex discovery missed threads created by `codex exec`.
- A `steer` message to a busy session was delivered as a separate turn
  instead of being injected.
- Agent session variables such as `CLAUDE_CODE_SESSION_ID` leaked from the
  terminal that started an agent into child agents, so a Hermes session
  started from a Claude terminal could be mistaken for that Claude session.
  Identity variables now count only when the nearest agent process above the
  caller is the agent that sets them, and the daemon removes them from its
  own environment.
- A configured agent command (`providers.<agent>.command`) was ignored on the
  first delivery after the daemon started.
- New Hermes sessions could not call Crewtalk during their first turn.
- On Linux and macOS, a backslash, quote or apostrophe in the path of the
  `crewtalk` binary would have produced a broken Hermes `config.yaml` entry.
  Paths are now quoted for YAML and for Python's `shlex`, and checked against
  both parsers. (Found by running the automated tests on Linux.)
- Codex runs hook commands with PowerShell on Windows, where a command that
  starts with a quoted path does not run. Earlier builds wrote exactly that
  into `~/.codex/hooks.json`, so on Windows Codex never ran Crewtalk's hooks.
  Hook commands now leave plain paths unquoted and quote for PowerShell in
  the Codex plugin on Windows.
- `hermes plugins enable` rewrites `config.yaml` and dropped the markers
  around the earlier setup, so the installer left the old entries behind. It
  now removes them first.
- Crewtalk's delivery note told recipients to "reply to acknowledge". In the
  first no-configuration test, the asking session thanked the answering one
  through Crewtalk, waking it for another paid turn. A message that answers
  one you sent now says not to reply just to acknowledge; the retest
  exchanged no acknowledgement.
- Under WSL, Linux Crewtalk found the Windows `claude` and `codex` that WSL puts
  on the Linux `PATH`, and `crewtalk setup` failed installing into them. Crewtalk
  now skips Windows drives (`/mnt/c/...`) under WSL.
- A reply that the Claude wait hook had already delivered was queued again
  by the delivery loop, which was working from an older copy of the
  message, and the `Stop` hook delivered it a second time. Updates from the
  delivery loop now apply only while no hook holds or has delivered the
  message.
- In sessions Claude Code can wake, the `Stop` hook also delivered messages,
  which showed the whole message as "Stop hook reported a problem" in the
  person's window. There, the wait hook alone delivers them now.
- Codex's automatic approval review refused `reply`, both in turns Crewtalk
  runs and in windows a person has open. Crewtalk's tools are approved in the
  turns it runs, and the Codex plugin approves `reply` and the read-only
  tools.
- A recipient that ended its turn without calling `reply` left the sender
  with nothing, and a Codex turn that failed on an unavailable default model
  failed silently. The sender now gets the session's last message or a
  notice.
- Sessions Crewtalk created were listed with their first message's raw
  `<crewtalk-message ...>` markup as their title. They now read
  "via Crewtalk: <first line>".
- Finding Codex sessions by folder read up to 500 sessions from Codex
  (26 seconds on the test machine).
- The result of `reply` told the session to wait for an answer to its
  answer.
- A Claude window closed without a `SessionEnd` hook (a killed terminal)
  left its wait hook running. The hook could have taken a message for the
  closed session and marked it delivered. The wait now ends when the
  agent's process is gone, and a message taken at that moment is not
  confirmed, so Crewtalk resumes the session instead.
- Claude Code sessions that began with a slash command were listed with
  Claude Code's command markup (`<local-command-caveat>...`) as their title.
- On Windows, a second update while an agent session still ran the copy
  that the first update had moved aside (`crewtalk.exe.old`) failed. That
  file could not be deleted to make room, and the installer had already
  stopped the daemon, so Crewtalk stayed stopped. The PowerShell installer
  and the double-click install now give the moved-aside copy a fresh name
  when `.old` is in use, and the PowerShell installer puts the earlier
  version back and restarts it if replacing fails. The daemon deletes the
  leftover copies once nothing runs them; before, they were never deleted.
- Hermes fires `on_session_end` at the end of every turn, not when the
  window closes (that is `on_session_finalize`). Crewtalk took it as the end
  of the session, so after each turn it marked an open Hermes window closed.
  Only its 5-minute guess kept the window counted as open, and a message
  sent later than that would have been run in a second, background Hermes
  process while the window stayed open. The end of a turn now counts as
  such, `on_session_finalize` as the end of the session, and the plugin's
  wait reports the window's process, so a closed window is noticed at once.
- An answer to an open, idle Hermes window waited until the person typed
  something there. The Hermes plugin now waits in the background while the
  window is idle and starts a turn with the message through Hermes's plugin
  interface (`inject_message`), as Claude Code and Codex windows are woken.
- The notice a sender gets when its message fails pointed to a Crewtalk
  `capabilities` tool, which does not exist. It now names
  `get_agent_capabilities`.
- With the Antigravity app closed, `crewtalk doctor` and `crewtalk agents`
  showed Antigravity with an empty version, since the app reports its
  version only while it runs. They now say "installed", and doctor adds
  "not running now (messages for it wait until it starts)".
- A daemon started from inside a project folder kept that folder in use, so
  on Windows it could not be renamed or deleted until Crewtalk stopped. The
  daemon now works from its own folder. A terminal `crewtalk send` to a new
  session still starts it in the terminal's folder, which the command line
  sends with the message.
- Notices named an Antigravity recipient "antigravity" instead of
  "Antigravity".

## Automated tests

`go test ./...` runs these on every push in CI on Windows, macOS and Linux:

- Daemon: dormant sessions resumed once; replies routed to the exact sender;
  idempotency; every session reachable with no folder limit; the
  `workspaces` limit when set; communication rules; repeat-loop,
  depth, rate and wake-up limits; invalid options; launch-identity binding;
  hook delivery to open sessions; queue mode never wakes; auto-wake off;
  expiry; uncertain outcomes reconciled, not repeated; restart recovery;
  inbox reads; waiting for messages; untrusted content framing.
- MCP server: initialization, tool list, Codex metadata identity.
- Identity: a launch token counts only for the agent it was issued to.
- Plugins: every generated file is valid; hook commands quote correctly for
  POSIX shells and PowerShell; the Hermes tool list matches its manifest; the
  repository's copy matches the generator.
- Installer: settings-file hooks from earlier builds removed without
  touching other entries; invalid JSON left untouched; Hermes config edits
  keep the user's config.
- Hooks, protocol, configuration, Codex sandbox detection, and skipping
  Windows drives under WSL.

CI also checks `install.sh` with shellcheck, builds the release files, and
runs `install.sh` (Linux, macOS) and `install.ps1` (Windows PowerShell 5.1)
against them, including an upgrade over an existing install.

## Reproducing the live tests

There is no one-command live suite yet: these tests need signed-in agents and
spend model tokens. Each scenario is a few `crewtalk send` commands or agent
prompts in a scratch workspace. Use a scratch `CREWTALK_HOME`, cheap models, and
`crewtalk messages show <id>`, which prints every delivery event, to check the
result. Contributions of a scripted live suite are welcome.
