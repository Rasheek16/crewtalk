package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/Rasheek16/peerchirp/internal/client"
	"github.com/Rasheek16/peerchirp/internal/config"
	"github.com/Rasheek16/peerchirp/internal/install"
	"github.com/Rasheek16/peerchirp/internal/sysx"
)

func displayName(id string) string {
	for _, a := range agentNames {
		if a.id == id {
			return a.name
		}
	}
	return id
}

// cmdSetup is the one step a person runs, once: install the plugin into
// every agent on this computer, wherever it runs (its command line, editor
// extensions, desktop app), make PeerChirp start at sign-in, and start it.
// From then on the daemon keeps the setup current: agents installed later
// are set up as they appear, and plugins an agent update drops come back.
// It asks nothing.
func cmdSetup(args []string) error {
	fs := flag.NewFlagSet("setup", flag.ExitOnError)
	dry := fs.Bool("dry-run", false, "only show what would change")
	noAutostart := fs.Bool("no-autostart", os.Getenv("PEERCHIRP_NO_AUTOSTART") == "1", "do not start PeerChirp when you sign in")
	check := fs.Bool("check", false, "only fix what changed, as PeerChirp does by itself every few minutes, and say what it did")
	fs.Parse(args)
	exe, err := selfPath()
	if err != nil {
		return err
	}
	if *check {
		out, err := install.Ensure(context.Background(), exe, false)
		for _, o := range out {
			line := o.Action
			if o.Exe != "" {
				line += " (found: " + install.Origin(o.Exe) + ")"
			}
			if o.Why != "" {
				line += ": " + o.Why
			}
			if o.Trusted > 0 {
				line += fmt.Sprintf("; trusted %d PeerChirp hook(s) in Codex", o.Trusted)
			}
			if o.Err != "" {
				line += ": " + o.Err
			}
			fmt.Printf("  %-14s %s\n", displayName(o.Agent), line)
		}
		return err
	}
	if *dry {
		for _, a := range foundAgents() {
			for _, s := range install.Plan(a, exe) {
				fmt.Printf("  [%s] %s: %s\n", s.Agent, s.Action, s.Detail)
			}
			if a == "codex" {
				fmt.Printf("  [codex] trust hooks: mark the PeerChirp plugin's own hooks trusted in Codex's settings\n")
			}
		}
		if !*noAutostart {
			fmt.Printf("  [peerchirp] start at sign-in: %s\n", install.Launcher(exe))
		}
		return nil
	}
	ctx := context.Background()
	fmt.Println("Setting up PeerChirp:")
	out, err := install.Ensure(ctx, exe, true)
	if err != nil && out == nil {
		return err
	}
	failed := err != nil
	found := 0
	for _, o := range out {
		name := displayName(o.Agent)
		switch o.Action {
		case "not found":
			fmt.Printf("  %-14s not installed\n", name)
		case "failed":
			failed = true
			fmt.Printf("  %-14s FAILED (%s)\n      %s\n", name, install.Origin(o.Exe), o.Err)
		default:
			found++
			line := "plugin installed"
			if o.Agent == "codex" {
				line += ", hooks trusted"
			}
			fmt.Printf("  %-14s %s (found: %s)\n", name, line, install.Origin(o.Exe))
		}
	}
	if !*noAutostart {
		if _, err := install.EnableAutostart(exe); err != nil {
			fmt.Printf("  %-14s will not start at sign-in: %v\n", "PeerChirp", err)
		} else {
			fmt.Printf("  %-14s starts when you sign in\n", "PeerChirp")
		}
	}
	if c, err := client.Connect(ctx, true); err == nil {
		fmt.Printf("  %-14s running\n", "PeerChirp")
		_ = c.Call(ctx, "reload_config", nil, cli, nil)
	} else {
		fmt.Printf("  %-14s not started (%v); agents start it when they first use it\n", "PeerChirp", err)
	}
	if cfg, err := config.Load(); err == nil && len(cfg.Workspaces) > 0 {
		fmt.Printf("\nNote: %s limits PeerChirp to these folders: %s. Remove \"workspaces\" from it to reach every session.\n", config.File(), strings.Join(cfg.Workspaces, "; "))
	}
	if found > 0 {
		fmt.Println("\nDone. This covers each agent everywhere it runs: its command line, its editor extensions and its desktop app.")
		fmt.Println("Agents you install later are set up by themselves within a few minutes; there is nothing to run again.")
		fmt.Println("Restart any agent session that is already open, then just ask, for example:")
		fmt.Println("  \"Ask Codex to review the changes in this folder.\"")
	} else {
		fmt.Println("\nNo supported agent is installed yet (Claude Code, Codex or Hermes Agent).")
		fmt.Println("PeerChirp is ready: install one and it is set up by itself within a few minutes.")
	}
	if failed {
		return fmt.Errorf("the plugin could not be installed into every agent; see above")
	}
	return nil
}

// keepSetUp is what the daemon runs to keep the agents' setup current.
func keepSetUp(ctx context.Context, logf func(string, ...any)) {
	exe, err := selfPath()
	if err != nil {
		return
	}
	install.RemoveLeftovers(exe)
	out, err := install.Ensure(ctx, exe, false)
	if errors.Is(err, install.ErrBusy) {
		return
	}
	if err != nil {
		logf("setup check: %v", err)
	}
	for _, o := range out {
		if !o.Changed() {
			continue
		}
		msg := fmt.Sprintf("setup check: %s %s (%s; found: %s)", o.Agent, o.Action, o.Why, install.Origin(o.Exe))
		if o.Trusted > 0 {
			msg += fmt.Sprintf("; trusted %d PeerChirp hook(s) in Codex", o.Trusted)
		}
		if o.Err != "" {
			msg += ": " + o.Err
		}
		logf("%s", msg)
	}
}

// doubleClick runs when a person double-clicks peerchirp.exe in Windows: it
// installs PeerChirp for this user, as the PowerShell installer does, and
// runs setup, then keeps the window open so the result can be read.
func doubleClick() int {
	code := 0
	if err := installAndSetUp(); err != nil {
		fmt.Printf("\nSetup did not finish: %v\n", err)
		code = 1
	}
	fmt.Print("\nPress Enter to close this window.")
	_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
	return code
}

func installAndSetUp() error {
	fmt.Printf("PeerChirp %s\n\n", version)
	exe, err := selfPath()
	if err != nil {
		return err
	}
	stopQuietly() // an earlier version may be running from the install folder
	target, err := install.InstallSelf(exe)
	if err != nil {
		return fmt.Errorf("installing into %s: %w", install.InstallDir(), err)
	}
	fmt.Printf("Installed to %s\n", target)
	if os.Getenv("PEERCHIRP_NO_MODIFY_PATH") != "1" {
		if added, err := install.AddToUserPath(install.InstallDir()); err != nil {
			fmt.Printf("Could not add %s to your PATH: %v\n", install.InstallDir(), err)
		} else if added {
			fmt.Printf("Added %s to your PATH. New terminals can run `peerchirp` by name.\n", install.InstallDir())
		}
	}
	fmt.Println()
	// Setup runs from the installed copy, so the plugins point at it and not
	// at the downloaded file.
	cmd := exec.Command(target, "setup")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

// stopQuietly stops a running daemon, if any, and waits for it to exit.
func stopQuietly() {
	c, err := client.Connect(context.Background(), false)
	if err != nil {
		return
	}
	pid := c.Info().PID
	if c.Call(context.Background(), "shutdown", nil, cli, nil) != nil {
		return
	}
	for i := 0; i < 100 && sysx.Alive(pid); i++ {
		time.Sleep(100 * time.Millisecond)
	}
}
