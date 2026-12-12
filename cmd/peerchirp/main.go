// Command peerchirp is the PeerChirp CLI: a local communication layer that lets
// independent AI agent sessions find, message, resume and answer each other.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Rasheek16/peerchirp/internal/adapter"
	"github.com/Rasheek16/peerchirp/internal/adapter/antigravity"
	"github.com/Rasheek16/peerchirp/internal/adapter/claude"
	"github.com/Rasheek16/peerchirp/internal/adapter/codex"
	"github.com/Rasheek16/peerchirp/internal/adapter/hermes"
	"github.com/Rasheek16/peerchirp/internal/client"
	"github.com/Rasheek16/peerchirp/internal/config"
	"github.com/Rasheek16/peerchirp/internal/daemon"
	"github.com/Rasheek16/peerchirp/internal/hooks"
	"github.com/Rasheek16/peerchirp/internal/install"
	"github.com/Rasheek16/peerchirp/internal/mcp"
	"github.com/Rasheek16/peerchirp/internal/plugin"
	"github.com/Rasheek16/peerchirp/internal/protocol"
	"github.com/Rasheek16/peerchirp/internal/sysx"
)

var version = "dev"

func registry() *adapter.Registry {
	return adapter.NewRegistry(claude.New(), codex.New(), hermes.New(), antigravity.New())
}

const usage = `PeerChirp - reliable communication between AI agent sessions

Usage: peerchirp <command> [flags]

Setup
  setup        Install the plugin into every agent on this computer and start PeerChirp
  install      Install the plugin into named agents (claude, codex, hermes, antigravity)
  uninstall    Remove the plugin (from every agent when none is named) and stop PeerChirp
  doctor       Check agents, plugins and the daemon

Daemon
  start        Start the background daemon
  stop         Stop the daemon
  status       Show daemon status

Inspect and talk
  agents       List agents and their verified capabilities
  sessions     List agent sessions on this computer
  open         Open a session in its agent's desktop app: peerchirp open <session id>
  send         Send a message from the terminal (as the local user)
  inbox        Show messages sent to the local user
  messages     List, show, cancel or purge messages
  logs         Show the daemon log

Internal (run by agents)
  daemon       Run the daemon in the foreground
  mcp          Run the MCP server on stdio
  hook         Handle an agent hook: peerchirp hook <claude|codex|hermes|antigravity> <event>
  tool         Run one PeerChirp tool with JSON arguments on stdin (Hermes plugin)
  plugin       plugin export <dir>: write the plugin files into a directory

  version      Print the version
`

func main() {
	daemon.Version = version
	if len(os.Args) < 2 {
		if sysx.OwnConsole() {
			// Double-clicked in Windows: set everything up.
			os.Exit(doubleClick())
		}
		fmt.Print(usage)
		os.Exit(2)
	}
	argv := os.Args[1:]
	if len(argv) >= 2 && argv[0] == "--home" {
		// Plugins pin a non-default PeerChirp home this way.
		_ = os.Setenv("PEERCHIRP_HOME", argv[1])
		argv = argv[2:]
	}
	if len(argv) == 0 {
		fmt.Print(usage)
		os.Exit(2)
	}
	cmd, args := argv[0], argv[1:]
	var err error
	switch cmd {
	case "daemon":
		err = daemon.Run(daemon.Options{Registry: registry(), KeepSetUp: keepSetUp})
	case "mcp":
		if len(args) > 0 && args[0] == "--whoami" {
			mcp.Debug()
			return
		}
		err = mcp.Serve(os.Stdin, os.Stdout)
	case "hook":
		if len(args) < 2 {
			return
		}
		if args[1] == hooks.WaitEvent {
			os.Exit(hooks.Wait(args[0], os.Stdin, os.Stdout, os.Stderr))
		}
		hooks.Run(args[0], args[1], os.Stdin, os.Stdout)
		return
	case "tool":
		os.Exit(cmdTool(args))
	case "plugin":
		err = cmdPlugin(args)
	case "setup":
		err = cmdSetup(args)
	case "install":
		err = cmdInstall(args, false)
	case "uninstall":
		err = cmdInstall(args, true)
	case "doctor":
		err = cmdDoctor(args)
	case "start":
		err = cmdStart()
	case "stop":
		err = cmdStop()
	case "status":
		err = cmdStatus(args)
	case "agents":
		err = cmdAgents(args)
	case "sessions":
		err = cmdSessions(args)
	case "send":
		err = cmdSend(args)
	case "inbox":
		err = cmdInbox(args)
	case "messages":
		err = cmdMessages(args)
	case "open":
		err = cmdOpen(args)
	case "logs":
		err = cmdLogs(args)
	case "version", "--version", "-v":
		fmt.Println("peerchirp", version)
	case "help", "--help", "-h":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", cmd, usage)
		os.Exit(2)
	}
	if err != nil {
		if pe, ok := err.(*protocol.Error); ok {
			fmt.Fprintf(os.Stderr, "error: %s: %s\n", pe.Code, pe.Message)
			if pe.Details != nil {
				b, _ := json.Marshal(pe.Details)
				fmt.Fprintf(os.Stderr, "details: %s\n", b)
			}
		} else {
			fmt.Fprintln(os.Stderr, "error:", err)
		}
		os.Exit(1)
	}
}

var cli = protocol.Caller{Source: "cli"}

func connect(autostart bool) (*client.Client, context.Context, context.CancelFunc, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	c, err := client.Connect(ctx, autostart)
	if err != nil {
		cancel()
		return nil, nil, nil, err
	}
	return c, ctx, cancel, nil
}

func printJSON(v any) {
	b, _ := json.MarshalIndent(v, "", "  ")
	fmt.Println(string(b))
}

type multi []string

func (m *multi) String() string     { return strings.Join(*m, ",") }
func (m *multi) Set(v string) error { *m = append(*m, v); return nil }

// ---------- setup / install / doctor ----------

// agentNames are the agents PeerChirp has a plugin for, in display order.
var agentNames = []struct{ id, name string }{{"claude", "Claude Code"}, {"codex", "Codex"}, {"hermes", "Hermes Agent"}, {"antigravity", "Antigravity"}}

// foundAgents lists the agents with a PeerChirp plugin that are installed on
// this computer.
func foundAgents() []string {
	find := map[string]func() (string, error){"claude": claude.Executable, "codex": codex.Executable, "hermes": hermes.Executable, "antigravity": antigravity.AnyExecutable}
	var out []string
	for _, a := range agentNames {
		if _, err := find[a.id](); err == nil {
			out = append(out, a.id)
		}
	}
	return out
}

// selfPath is this binary's real path, which the plugins run.
func selfPath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	return exe, nil
}

func cmdInstall(args []string, uninstall bool) error {
	name := "install"
	if uninstall {
		name = "uninstall"
	}
	fs := flag.NewFlagSet(name, flag.ExitOnError)
	yes := fs.Bool("yes", false, "apply without asking")
	dry := fs.Bool("dry-run", false, "only show what would change")
	agents := parseInterspersed(fs, args)
	everything := len(agents) == 0 || (len(agents) == 1 && agents[0] == "all")
	if everything {
		if uninstall {
			// Every agent holding the plugin, also one whose program is not
			// found any more.
			agents = install.UninstallTargets()
		} else if agents = foundAgents(); len(agents) == 0 {
			return fmt.Errorf("no supported agent was found on this computer")
		}
	}
	exe, err := selfPath()
	if err != nil {
		return err
	}
	for _, a := range agents {
		if !slices.Contains(install.Agents, a) {
			return fmt.Errorf("peerchirp can install into %s; %q is not supported", strings.Join(install.Agents, ", "), a)
		}
	}
	if !uninstall {
		fmt.Println("PeerChirp will make these changes:")
		for _, a := range agents {
			for _, s := range install.Plan(a, exe) {
				fmt.Printf("  [%s] %s: %s\n", s.Agent, s.Action, s.Detail)
			}
		}
	} else {
		fmt.Printf("PeerChirp will remove its plugin from: %s\n", strings.Join(agents, ", "))
		if everything {
			fmt.Println("and stop its daemon.")
		}
	}
	if *dry {
		return nil
	}
	if !*yes && !confirm("Proceed?") {
		return fmt.Errorf("cancelled")
	}
	ctx := context.Background()
	var installed []install.Outcome
	if !uninstall {
		installed, err = install.EnsureAgents(ctx, exe, true, agents)
		if err != nil && installed == nil {
			return err
		}
	}
	for i, a := range agents {
		var steps []install.Step
		if uninstall {
			steps = install.Uninstall(ctx, a)
			if err := install.MarkRemoved(a); err != nil {
				fmt.Printf("  [%s] could not record the removal (%v); PeerChirp may add the plugin again\n", a, err)
			}
		} else {
			steps = installed[i].Steps
			if o := installed[i]; o.Action == "failed" && len(steps) == 0 {
				steps = []install.Step{{Agent: a, Action: "install plugin", Err: o.Err}}
			}
		}
		for _, s := range steps {
			status := "done"
			switch {
			case !s.Done && s.Err != "":
				status = "FAILED: " + s.Err
			case !s.Done:
				status = "skipped"
			}
			fmt.Printf("  [%s] %s: %s\n", s.Agent, s.Action, status)
		}
	}
	if !uninstall {
		fmt.Println("\nRestart open agent sessions so they load the plugin. Then just ask, for example \"ask Codex to review this\": the agent uses PeerChirp on its own.")
	} else if everything {
		if err := install.DisableAutostart(); err != nil {
			fmt.Printf("Could not stop PeerChirp starting at sign-in: %v\n", err)
		}
		_ = cmdStop()
		fmt.Printf("\nTo remove PeerChirp itself, delete %s and, with its message history, %s.\n", exe, config.Home())
	}
	return nil
}

func confirm(q string) bool {
	fmt.Printf("%s [y/N] ", q)
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	line = strings.ToLower(strings.TrimSpace(line))
	return line == "y" || line == "yes"
}

func cmdDoctor(args []string) error {
	ok := true
	check := func(good bool, label, detail string) {
		mark := "ok  "
		if !good {
			mark, ok = "FAIL", false
		}
		fmt.Printf("[%s] %s", mark, label)
		if detail != "" {
			fmt.Printf(": %s", detail)
		}
		fmt.Println()
	}
	cfg, err := config.Load()
	check(err == nil, "configuration", config.File())
	if len(cfg.Workspaces) > 0 {
		fmt.Printf("[info] limited to these folders: %s\n", strings.Join(cfg.Workspaces, "; "))
	}
	c, cerr := client.Connect(context.Background(), false)
	if cerr == nil {
		var st map[string]any
		_ = c.Call(context.Background(), "status", nil, cli, &st)
		check(true, "daemon", fmt.Sprintf("pid %v, version %v, schema v%v, %v queued", st["pid"], st["version"], st["schema_version"], st["queued"]))
	} else {
		check(false, "daemon", "not running (`peerchirp start`); agents start it automatically when they use PeerChirp")
	}
	ctx := context.Background()
	for _, a := range registry().All() {
		r := a.Detect(ctx, cfg)
		detail := installedText(r)
		if r.Installed {
			if av, ok := a.(adapter.Availability); ok {
				if up, _ := av.Available(ctx, ""); !up {
					detail += ", not running now (messages for it wait until it starts)"
				}
			}
			if exe, err := install.AgentExe(a.Name()); err == nil {
				detail += " (found: " + install.Origin(exe) + ")"
			}
		}
		fmt.Printf("[info] %s: %s\n", r.DisplayName, detail)
		if r.Installed && slices.Contains(install.Agents, a.Name()) {
			switch {
			case install.Installed(a.Name()):
				fmt.Printf("[ok  ]   %s plugin: installed\n", a.Name())
				if a.Name() == "claude" && !install.ClaudeReplyAllowed() {
					fmt.Printf("[warn]   claude: PeerChirp's reply tool is not allowed in %s; with auto mode on, Claude Code may stop sessions answering - run `peerchirp install claude`\n", install.ClaudeSettingsPath())
				}
				if a.Name() == "antigravity" && !install.AntigravityToolsAllowed() {
					fmt.Printf("[warn]   antigravity: PeerChirp's reply tool is not allowed in %s; Antigravity asks before a conversation answers - run `peerchirp install antigravity`\n", install.AntigravitySettingsPath())
				}
				if a.Name() == "codex" {
					if exe, err := selfPath(); err == nil {
						if keys, err := codex.UntrustedPluginHooks(ctx, exe); err == nil && len(keys) > 0 {
							fmt.Printf("[warn]   codex: %d PeerChirp hook(s) await review in Codex - run `peerchirp setup`, or trust them in Codex's hooks screen\n", len(keys))
						}
					}
				}
				if install.LegacyInstalled(a.Name()) {
					fmt.Printf("[warn]   %s: the settings-file setup from an earlier version is also present - run `peerchirp install %s` to remove it\n", a.Name(), a.Name())
				}
			case install.LegacyInstalled(a.Name()):
				fmt.Printf("[warn]   %s: set up the earlier way (settings files) - run `peerchirp install %s` to switch to the plugin\n", a.Name(), a.Name())
			default:
				// PeerChirp still reaches the agent's sessions without the
				// plugin (dormant sessions are resumed), but the agent
				// cannot start conversations or reply on its own.
				fmt.Printf("[warn]   %s plugin: not installed - run `peerchirp install %s` so its sessions can message other agents and receive messages while open\n", a.Name(), a.Name())
			}
		}
		if r.Installed {
			for _, n := range r.Notes {
				if strings.Contains(n, "not offered") || strings.Contains(n, "failed") || strings.Contains(n, "will not drive") {
					fmt.Printf("[warn]   %s\n", n)
				}
			}
		}
	}
	if install.AutostartEnabled() {
		fmt.Println("[ok  ] starts at sign-in")
	} else {
		fmt.Println("[info] does not start at sign-in (agents start it when they use it); `peerchirp setup` turns that on")
	}
	if !cfg.KeepAgentsSetUp {
		fmt.Println("[info] keep_agents_set_up is off: agents installed later are not set up by themselves")
	}
	if !ok {
		return fmt.Errorf("some checks failed")
	}
	return nil
}

// ---------- daemon control ----------

func cmdStart() error {
	if c, err := client.Connect(context.Background(), false); err == nil {
		fmt.Printf("daemon already running (pid %d)\n", c.Info().PID)
		return nil
	}
	c, err := client.Connect(context.Background(), true)
	if err != nil {
		return err
	}
	fmt.Printf("daemon started (pid %d)\n", c.Info().PID)
	return nil
}

func cmdStop() error {
	c, err := client.Connect(context.Background(), false)
	if err != nil {
		fmt.Println("daemon is not running")
		return nil
	}
	pid := c.Info().PID
	if err := c.Call(context.Background(), "shutdown", nil, cli, nil); err != nil {
		return err
	}
	for i := 0; i < 400 && sysx.Alive(pid); i++ {
		time.Sleep(100 * time.Millisecond)
	}
	fmt.Println("daemon stopped")
	return nil
}

func cmdStatus(args []string) error {
	c, ctx, cancel, err := connect(false)
	if err != nil {
		return err
	}
	defer cancel()
	var st map[string]any
	if err := c.Call(ctx, "status", nil, cli, &st); err != nil {
		return err
	}
	printJSON(st)
	return nil
}

// ---------- inspection ----------

func cmdAgents(args []string) error {
	fs := flag.NewFlagSet("agents", flag.ExitOnError)
	asJSON := fs.Bool("json", false, "print JSON")
	fs.Parse(args)
	cfg, _ := config.Load()
	ctx := context.Background()
	var reports []adapter.Report
	for _, a := range registry().All() {
		reports = append(reports, a.Detect(ctx, cfg))
	}
	if *asJSON {
		printJSON(reports)
		return nil
	}
	caps := []string{adapter.CapDiscover, adapter.CapHistory, adapter.CapObserveState, adapter.CapCreate, adapter.CapResume, adapter.CapLiveDelivery, adapter.CapWakeIdle, adapter.CapSteer}
	for _, r := range reports {
		fmt.Printf("%s (%s): %s\n", r.DisplayName, r.Provider, installedText(r))
		for _, c := range caps {
			fmt.Printf("    %-28s %s\n", c, r.Capabilities[c])
		}
	}
	return nil
}

// installedText is how the CLI shows whether an agent is installed: its
// version, or "installed" when the version is not known (Antigravity reports
// its version only while the app runs).
func installedText(r adapter.Report) string {
	switch {
	case !r.Installed:
		return "not installed"
	case r.Version == "":
		return "installed"
	default:
		return r.Version
	}
}

func cmdSessions(args []string) error {
	fs := flag.NewFlagSet("sessions", flag.ExitOnError)
	agent := fs.String("agent", "", "provider filter")
	query := fs.String("query", "", "search text")
	limit := fs.Int("limit", 30, "maximum sessions")
	asJSON := fs.Bool("json", false, "print JSON")
	fs.Parse(args)
	c, ctx, cancel, err := connect(true)
	if err != nil {
		return err
	}
	defer cancel()
	var sessions []protocol.SessionInfo
	if err := c.Call(ctx, "list_sessions", map[string]any{"agent": *agent, "query": *query, "limit": *limit}, cli, &sessions); err != nil {
		return err
	}
	if *asJSON {
		printJSON(sessions)
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "SESSION\tSTATE\tLAST ACTIVITY\tDIRECTORY\tTITLE")
	for _, s := range sessions {
		last := ""
		if s.LastActivity != nil {
			last = s.LastActivity.Local().Format("2006-01-02 15:04")
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", s.UID, s.State, last, s.Cwd, clip(s.Title, 50))
	}
	return w.Flush()
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// ---------- messaging ----------

func cmdSend(args []string) error {
	fs := flag.NewFlagSet("send", flag.ExitOnError)
	to := fs.String("to", "", "destination: <provider>:<session id>, <provider>:new, or <provider> with --folder")
	msg := fs.String("message", "", "message text (or pipe it on stdin)")
	model := fs.String("model", "", "new session: model")
	effort := fs.String("effort", "", "new session: reasoning effort")
	ws := fs.String("workspace", "", "new session: working directory")
	mode := fs.String("mode", "", "new session: execution/permission mode")
	title := fs.String("title", "", "new session: title")
	opts := optionFlag{}
	fs.Var(opts, "option", "new session: agent-specific option key=value (repeatable)")
	conv := fs.String("conversation", "", "continue a conversation")
	idem := fs.String("idempotency-key", "", "idempotency key")
	deliveryMode := fs.String("delivery", "", "auto, queue or steer")
	wait := fs.Duration("wait", 0, "wait up to this long for the message to finish processing")
	folder := fs.String("folder", "", "with --to naming an agent (e.g. codex): its session working in this folder")
	fs.Parse(args)
	text := *msg
	if text == "" {
		b, _ := io.ReadAll(io.LimitReader(os.Stdin, 1<<20))
		text = string(b)
	}
	params := map[string]any{"to": *to, "message": text, "conversation_id": *conv, "idempotency_key": *idem}
	if *folder != "" {
		if abs, err := filepath.Abs(*folder); err == nil {
			*folder = abs
		}
		params["folder"] = *folder
	}
	if *deliveryMode != "" {
		params["delivery"] = map[string]any{"mode": *deliveryMode}
	}
	// Always forward session options; the daemon rejects them for existing
	// sessions instead of the CLI silently dropping them.
	spec := map[string]any{}
	if *ws == "" && strings.HasSuffix(*to, ":new") {
		// A new session starts in this terminal's folder, not the daemon's.
		if wd, err := os.Getwd(); err == nil {
			*ws = wd
		}
	}
	for k, v := range map[string]string{"model": *model, "effort": *effort, "workspace": *ws, "mode": *mode, "title": *title} {
		if v != "" {
			spec[k] = v
		}
	}
	if len(opts) > 0 {
		spec["options"] = map[string]string(opts)
	}
	if len(spec) > 0 {
		params["new_session"] = spec
	}
	c, ctx, cancel, err := connect(true)
	if err != nil {
		return err
	}
	defer cancel()
	var res map[string]any
	if err := c.Call(ctx, "send_message", params, cli, &res); err != nil {
		return err
	}
	printJSON(res)
	if *wait > 0 {
		id, _ := res["message_id"].(string)
		return waitFor(ctx, c, id, *wait)
	}
	return nil
}

func waitFor(ctx context.Context, c *client.Client, id string, d time.Duration) error {
	deadline := time.Now().Add(d)
	var st map[string]any
	for time.Now().Before(deadline) {
		if err := c.Call(ctx, "get_message_status", map[string]any{"message_id": id}, cli, &st); err != nil {
			return err
		}
		ds, es := st["delivery_state"], st["execution_state"]
		if ds == "failed" || ds == "expired" || ds == "cancelled" || es == "completed" || es == "failed" || es == "unknown" {
			break
		}
		time.Sleep(2 * time.Second)
	}
	printJSON(st)
	return nil
}

func cmdInbox(args []string) error {
	fs := flag.NewFlagSet("inbox", flag.ExitOnError)
	all := fs.Bool("all", false, "include read messages")
	wait := fs.Int("wait", 0, "wait up to N seconds for a new message")
	fs.Parse(args)
	c, ctx, cancel, err := connect(true)
	if err != nil {
		return err
	}
	defer cancel()
	var res map[string]any
	if *wait > 0 {
		err = c.Call(ctx, "wait_for_messages", map[string]any{"timeout_seconds": *wait}, cli, &res)
	} else {
		unread := !*all
		err = c.Call(ctx, "get_inbox", map[string]any{"unread_only": unread, "limit": 50}, cli, &res)
	}
	if err != nil {
		return err
	}
	printJSON(res)
	return nil
}

// cmdOpen opens a session in its agent's desktop app, through the app's own
// link (for a Claude Code session, the Claude desktop app adds it to its
// Code tab), or prints how to open it where the agent has no such link.
func cmdOpen(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: peerchirp open <session id>, such as claude:<id> (peerchirp sessions lists them)")
	}
	c, ctx, cancel, err := connect(true)
	if err != nil {
		return err
	}
	defer cancel()
	var si protocol.SessionInfo
	if err := c.Call(ctx, "get_session", map[string]any{"session_id": args[0]}, cli, &si); err != nil {
		return err
	}
	for _, h := range si.Open {
		if h.Link == "" || !appLink(h.Link) {
			continue
		}
		if err := sysx.OpenLink(h.Link); err != nil {
			return fmt.Errorf("could not open %s: %w", h.Link, err)
		}
		fmt.Printf("Opened %s in the %s.\n", si.UID, h.Where)
		return nil
	}
	if len(si.Open) == 0 {
		return fmt.Errorf("PeerChirp does not know how to open %s", si.UID)
	}
	fmt.Printf("%s has no app link. Open it:\n", si.UID)
	for _, h := range si.Open {
		fmt.Printf("  %s: %s\n", h.Where, h.How)
	}
	return nil
}

// appLink reports whether a link is one of the agent apps' own links, the
// only kind peerchirp open hands to the system.
func appLink(link string) bool {
	for _, p := range []string{"claude://resume?session=", "codex://threads/"} {
		if strings.HasPrefix(link, p) {
			return true
		}
	}
	return false
}

func cmdMessages(args []string) error {
	c, ctx, cancel, err := connect(true)
	if err != nil {
		return err
	}
	defer cancel()
	if len(args) > 0 {
		switch args[0] {
		case "show":
			if len(args) < 2 {
				return fmt.Errorf("usage: peerchirp messages show <message id>")
			}
			var st map[string]any
			if err := c.Call(ctx, "get_message_status", map[string]any{"message_id": args[1]}, cli, &st); err != nil {
				return err
			}
			printJSON(st)
			return nil
		case "cancel":
			if len(args) < 2 {
				return fmt.Errorf("usage: peerchirp messages cancel <message id>")
			}
			var st map[string]any
			if err := c.Call(ctx, "cancel_message", map[string]any{"message_id": args[1]}, cli, &st); err != nil {
				return err
			}
			printJSON(st)
			return nil
		case "conversation":
			if len(args) < 2 {
				return fmt.Errorf("usage: peerchirp messages conversation <conversation id>")
			}
			var st map[string]any
			if err := c.Call(ctx, "get_conversation", map[string]any{"conversation_id": args[1]}, cli, &st); err != nil {
				return err
			}
			printJSON(st)
			return nil
		case "purge":
			fs := flag.NewFlagSet("purge", flag.ExitOnError)
			days := fs.Int("older-than-days", 0, "delete finished messages older than N days (0 = all finished messages)")
			fs.Parse(args[1:])
			var res map[string]any
			if err := c.Call(ctx, "purge", map[string]any{"older_than_days": *days}, cli, &res); err != nil {
				return err
			}
			printJSON(res)
			return nil
		}
	}
	fs := flag.NewFlagSet("messages", flag.ExitOnError)
	limit := fs.Int("limit", 30, "maximum messages")
	asJSON := fs.Bool("json", false, "print JSON")
	fs.Parse(args)
	var msgs []protocol.Message
	if err := c.Call(ctx, "recent_messages", map[string]any{"limit": *limit}, cli, &msgs); err != nil {
		return err
	}
	if *asJSON {
		printJSON(msgs)
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "MESSAGE\tCREATED\tFROM\tTO\tDELIVERY\tEXECUTION\tVIA")
	for _, m := range msgs {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", m.ID, m.CreatedAt.Local().Format("01-02 15:04:05"), clip(m.From.UID(), 30), clip(m.To.UID(), 30), m.DeliveryState, m.ExecutionState, m.DeliveredVia)
	}
	return w.Flush()
}

func cmdLogs(args []string) error {
	fs := flag.NewFlagSet("logs", flag.ExitOnError)
	n := fs.Int("n", 50, "lines")
	fs.Parse(args)
	b, err := os.ReadFile(config.Path("logs", "daemon.log"))
	if err != nil {
		return err
	}
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if len(lines) > *n {
		lines = lines[len(lines)-*n:]
	}
	fmt.Println(strings.Join(lines, "\n"))
	return nil
}

// optionFlag collects repeated --option key=value flags.
type optionFlag map[string]string

func (o optionFlag) String() string { return "" }

func (o optionFlag) Set(v string) error {
	k, val, ok := strings.Cut(v, "=")
	if !ok || strings.TrimSpace(k) == "" {
		return fmt.Errorf("expected key=value, got %q", v)
	}
	o[strings.TrimSpace(k)] = strings.TrimSpace(val)
	return nil
}

// parseInterspersed parses flags that appear before, between or after
// positional arguments, and returns the positional arguments.
func parseInterspersed(fs *flag.FlagSet, args []string) []string {
	var pos []string
	for {
		fs.Parse(args)
		args = fs.Args()
		if len(args) == 0 {
			return pos
		}
		pos = append(pos, args[0])
		args = args[1:]
	}
}

// cmdTool runs one tool as the calling agent session. Arguments are a JSON
// object on stdin; the result (or {"error": ...}) is printed as JSON.
func cmdTool(args []string) int {
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: peerchirp tool <name> < arguments.json")
		return 2
	}
	raw, err := io.ReadAll(io.LimitReader(os.Stdin, 8<<20))
	if err != nil {
		raw = nil
	}
	timeout := 2 * time.Minute
	if args[0] == "wait_for_messages" {
		timeout = 11 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	text, _, err := mcp.CallTool(ctx, args[0], json.RawMessage(strings.TrimSpace(string(raw))), client.DetectCaller())
	if err != nil {
		b, _ := json.MarshalIndent(map[string]any{"error": protocol.AsError(err)}, "", "  ")
		fmt.Println(string(b))
		return 1
	}
	fmt.Println(text)
	return 0
}

// cmdPlugin writes the plugin tree. With no --exe the plugins run `peerchirp`
// from PATH, which is what the repository's copy uses.
func cmdPlugin(args []string) error {
	if len(args) < 1 || args[0] != "export" {
		return fmt.Errorf("usage: peerchirp plugin export [--exe <path>] <dir>")
	}
	fs := flag.NewFlagSet("plugin export", flag.ContinueOnError)
	exe := fs.String("exe", "peerchirp", "peerchirp binary the plugins run")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: peerchirp plugin export [--exe <path>] <dir>")
	}
	return plugin.Write(fs.Arg(0), plugin.Options{Exe: *exe, Windows: runtime.GOOS == "windows"})
}
