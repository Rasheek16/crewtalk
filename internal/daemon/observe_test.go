package daemon

import (
	"context"
	"os"
	"os/exec"
	"testing"

	"github.com/Rasheek16/peerchirp/internal/protocol"
)

// A provider that only guesses a session may be open (Hermes, from other
// running Hermes processes) must not override what the session's own hooks
// reported about the process that had it open.
func TestHookReportBeatsAGuess(t *testing.T) {
	d, fa, ws := testDaemon(t, nil)
	ctx := context.Background()
	fa.states["a"] = protocol.SessionIdle // the guess: no process behind it
	si := fa.sessions["a"]
	hook := func(event string, pid int) {
		t.Helper()
		if _, err := d.hookEvent(ctx, HookEvent{Provider: "fake", Event: event, SessionID: "a", Cwd: ws, AgentPID: pid}); err != nil {
			t.Fatal(err)
		}
	}

	hook("Register", os.Getpid())
	if o := d.observe(ctx, si); o.State != protocol.SessionIdle || o.PID != os.Getpid() {
		t.Fatalf("open window: %+v", o)
	}

	hook("SessionEnd", os.Getpid())
	if o := d.observe(ctx, si); o.State != protocol.SessionDormant {
		t.Fatalf("the window closed, but the guess won: %+v", o)
	}

	gone := exec.Command(os.Args[0], "-test.run=^$")
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	hook("Register", gone.Process.Pid)
	if o := d.observe(ctx, si); o.State != protocol.SessionDormant {
		t.Fatalf("the window's process is gone, but the guess won: %+v", o)
	}

	// With no hook report, the guess is all there is.
	fa.states["b"] = protocol.SessionIdle
	if o := d.observe(ctx, fa.sessions["b"]); o.State != protocol.SessionIdle {
		t.Fatalf("guess without hooks: %+v", o)
	}
}
