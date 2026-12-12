package antigravity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/Rasheek16/peerchirp/internal/adapter"
	"github.com/Rasheek16/peerchirp/internal/protocol"
	"github.com/Rasheek16/peerchirp/internal/sysx"
)

// The Antigravity CLI (agy) keeps its conversations apart from the app's,
// in ~/.gemini/antigravity-cli with the same layout (brain/<id>/...), and
// loads the same plugins from ~/.gemini/config/plugins: PeerChirp's hooks and
// tools run in it as in the app. A conversation lives in the front end that
// started it. One started in agy is resumed with `agy --conversation <id>
// --print`, and never goes through the app; an open agy window takes a
// message through PeerChirp's hooks.

// CLIHome is where the Antigravity CLI keeps its conversations.
func CLIHome() string {
	if h := os.Getenv("PEERCHIRP_ANTIGRAVITY_CLI_HOME"); h != "" {
		return h
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".gemini", "antigravity-cli")
}

// IsCLI reports whether a conversation belongs to the Antigravity CLI: agy
// keeps each in conversations/<id>.db, and deleting one there leaves its
// brain/<id> folder behind.
func IsCLI(id string) bool {
	if protocol.ValidateNativeID(id) != nil {
		return false
	}
	_, err := os.Stat(filepath.Join(CLIHome(), "conversations", id+".db"))
	return err == nil
}

// AnyExecutable finds the Antigravity app, else its CLI: either one loads
// the PeerChirp plugin from the same folder.
func AnyExecutable() (string, error) {
	if p, err := Executable(); err == nil {
		return p, nil
	}
	if p, err := cliExe(); err == nil {
		return p, nil
	}
	return "", errors.New("neither the Antigravity app nor its CLI (agy) is installed")
}

// CLIExecutable finds the Antigravity CLI.
func CLIExecutable() (string, error) {
	return sysx.FindExe("agy", "", func() []string {
		name := "agy"
		if runtime.GOOS == "windows" {
			local := os.Getenv("LOCALAPPDATA")
			return []string{filepath.Join(local, "agy", "bin", "agy.exe")}
		}
		return []string{sysx.HomeFile(".local", "bin", name)}
	})
}

// cliClosed is the state source of a CLI conversation no agy window has open.
const cliClosed = "not open in an Antigravity CLI window"

// cliOpenSource is the state source of one an agy window has open.
const cliOpenSource = "open in an Antigravity CLI window"

// cliOpen reports whether an agy window has a conversation open, and which
// process that is when the system can tell: agy holds presence/<id>.lock
// while a window has the conversation open (not during an `agy --print`
// turn), and lets it go when the window closes.
func cliOpen(id string) (open bool, pid int) {
	p := filepath.Join(CLIHome(), "presence", id+".lock")
	if !sysx.Locked(p) {
		return false, 0
	}
	pids, _ := sysx.Holders(p)
	for _, h := range pids {
		if sysx.Alive(h) {
			return true, h
		}
	}
	return true, 0
}

// cliExe finds agy; tests replace it.
var cliExe = CLIExecutable

// cliSessions lists the CLI's conversations, most recent first.
func cliSessions(limit int) []protocol.SessionInfo {
	all := sessionsIn(CLIHome(), 0, cliClosed)
	out := all[:0]
	for _, si := range all {
		if IsCLI(si.NativeID) {
			out = append(out, si)
		}
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

// sessionsIn lists the conversations kept under home, most recent first.
func sessionsIn(home string, limit int, closed string) []protocol.SessionInfo {
	dirs, _ := os.ReadDir(filepath.Join(home, "brain"))
	type found struct {
		id  string
		mod time.Time
	}
	var all []found
	for _, d := range dirs {
		if !d.IsDir() || protocol.ValidateNativeID(d.Name()) != nil {
			continue
		}
		if p, err := transcriptIn(home, d.Name()); err == nil {
			all = append(all, found{d.Name(), modTime(p)})
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].mod.After(all[j].mod) })
	if limit > 0 && len(all) > limit {
		all = all[:limit]
	}
	out := make([]protocol.SessionInfo, 0, len(all))
	for _, fd := range all {
		si := offlineInfo(fd.id, fd.mod)
		si.StateSource = closed
		out = append(out, si)
	}
	return out
}

// maxCLIPrompt keeps a message well inside the Windows command-line limit
// (32,767 characters): agy takes the prompt as an argument.
const maxCLIPrompt = 24 * 1024

// cliOutput is what `agy --print --output-format json` prints.
type cliOutput struct {
	ConversationID string `json:"conversation_id"`
	Status         string `json:"status"`
	Response       string `json:"response"`
	Error          string `json:"error"`
}

// runCLI runs one turn in an Antigravity CLI conversation, creating one when
// req.NativeID is empty, without a window: `agy --print`, which ends when
// the turn does.
func (a *Adapter) runCLI(ctx context.Context, req adapter.TurnRequest, obs adapter.TurnObserver) adapter.TurnResult {
	res := adapter.TurnResult{NativeID: req.NativeID}
	exe, err := cliExe()
	if err != nil {
		res.Err = protocol.Errorf(protocol.CodeProviderUnavailable, "the Antigravity CLI (agy) is not installed: %v", err)
		return res
	}
	if req.NativeID != "" {
		if open, _ := cliOpen(req.NativeID); open {
			// Never a second writer: the window takes it at its next turn.
			res.Err = fmt.Errorf("agy: %w", adapter.ErrOpenElsewhere)
			return res
		}
	}
	if len(req.Prompt) > maxCLIPrompt {
		res.Err = protocol.Errorf(protocol.CodeInvalidOption, "message too long for the Antigravity CLI (%d bytes; at most %d)", len(req.Prompt), maxCLIPrompt)
		return res
	}
	args := []string{}
	if req.NativeID != "" {
		args = append(args, "--conversation", req.NativeID)
	} else if n := req.New; n != nil && n.Model != "" && n.Model != "default" {
		args = append(args, "--model", n.Model)
	}
	args = append(args, "--print", req.Prompt, "--output-format", "json")
	tctx := ctx
	if req.Timeout > 0 {
		var cancel context.CancelFunc
		tctx, cancel = context.WithTimeout(ctx, req.Timeout)
		defer cancel()
	}
	cmd := exec.CommandContext(tctx, exe, args...)
	cmd.Dir = req.Cwd
	if st, err := os.Stat(cmd.Dir); cmd.Dir == "" || err != nil || !st.IsDir() {
		cmd.Dir, _ = os.UserHomeDir()
	}
	cmd.Env = os.Environ()
	if req.LaunchToken != "" {
		cmd.Env = append(cmd.Env, "PEERCHIRP_LAUNCH_TOKEN="+req.LaunchToken)
	}
	if req.PeerChirpHome != "" {
		cmd.Env = append(cmd.Env, "PEERCHIRP_HOME="+req.PeerChirpHome)
	}
	sysx.Background(cmd)
	if req.NativeID != "" {
		if obs.Session != nil {
			obs.Session(req.NativeID)
		}
		a.setActive(req.NativeID, true)
		defer a.setActive(req.NativeID, false)
	}
	out, runErr := cmd.Output()
	var o cliOutput
	parsed := json.Unmarshal(lastJSON(out), &o) == nil && o.ConversationID != ""
	if parsed {
		res.NativeID = o.ConversationID
		if req.NativeID == "" && obs.Session != nil {
			obs.Session(o.ConversationID)
		}
	}
	switch {
	case !parsed && tctx.Err() != nil:
		// It may have reached the conversation before it was stopped.
		res.Uncertain = req.NativeID != ""
		res.Err = fmt.Errorf("agy turn timed out or was cancelled: %w", tctx.Err())
		return res
	case !parsed:
		res.Err = fmt.Errorf("agy did not run the turn: %v: %s", runErr, clip(strings.TrimSpace(stderrOf(runErr, out)), 300))
		return res
	}
	res.Delivered = true
	res.Evidence = "agy --print ran the turn in conversation " + o.ConversationID
	if obs.Delivered != nil {
		obs.Delivered(res.Evidence)
	}
	if !strings.EqualFold(o.Status, "SUCCESS") {
		why := strings.TrimSpace(o.Error)
		if why == "" {
			why = strings.TrimSpace(o.Response)
		}
		res.Err = fmt.Errorf("agy turn ended with %s: %s", o.Status, clip(why, 300))
		return res
	}
	res.Completed, res.FinalText = true, strings.TrimSpace(o.Response)
	return res
}

// lastJSON is the last line of output that is a JSON object: agy prints
// its result last.
func lastJSON(out []byte) []byte {
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); strings.HasPrefix(l, "{") {
			return []byte(l)
		}
	}
	return nil
}

func stderrOf(err error, out []byte) string {
	var ee *exec.ExitError
	if errors.As(err, &ee) && len(ee.Stderr) > 0 {
		return string(ee.Stderr)
	}
	return string(out)
}
