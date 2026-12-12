package antigravity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Rasheek16/peerchirp/internal/adapter"
	"github.com/Rasheek16/peerchirp/internal/protocol"
	"github.com/Rasheek16/peerchirp/internal/sysx"
)

const idC = "5c1e9a40-2b7d-4e8f-9a61-0d3b7c2e4f18"

// TestMain keeps the tests away from the machine's own agy and its
// conversations, and lets the test binary stand in for agy.
func TestMain(m *testing.M) {
	if os.Getenv("PEERCHIRP_FAKE_AGY") == "1" {
		os.Exit(fakeAgy(os.Args[1:]))
	}
	dir, err := os.MkdirTemp("", "agy-cli-home")
	if err != nil {
		panic(err)
	}
	os.Setenv("PEERCHIRP_ANTIGRAVITY_CLI_HOME", dir)
	cliExe = func() (string, error) { return "", errors.New("agy not installed") }
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// fakeAgy answers like `agy --print --output-format json`.
func fakeAgy(args []string) int {
	id, prompt := "9d4c1f6e-0000-4000-8000-00000000000a", ""
	for i := 0; i+1 < len(args); i++ {
		switch args[i] {
		case "--conversation":
			id = args[i+1]
		case "--print":
			prompt = args[i+1]
		}
	}
	status := "SUCCESS"
	if strings.Contains(prompt, "fail") {
		status = "ERROR"
	}
	b, _ := json.Marshal(map[string]any{"conversation_id": id, "status": status, "response": "got: " + prompt + "\n"})
	fmt.Println("some log line")
	fmt.Println(string(b))
	return 0
}

func useFakeAgy(t *testing.T) {
	t.Helper()
	t.Setenv("PEERCHIRP_FAKE_AGY", "1")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	old := cliExe
	cliExe = func() (string, error) { return exe, nil }
	t.Cleanup(func() { cliExe = old })
}

// writeCLIConversation writes a conversation the way agy keeps one.
func writeCLIConversation(t *testing.T, home, id string) {
	t.Helper()
	writeTranscriptIn(t, home, id, cliStep)
	db := filepath.Join(home, "conversations", id+".db")
	if err := os.MkdirAll(filepath.Dir(db), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(db, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func cliHome(t *testing.T) string {
	t.Helper()
	h := t.TempDir()
	t.Setenv("PEERCHIRP_ANTIGRAVITY_CLI_HOME", h)
	return h
}

const cliStep = `{"step_index":0,"type":"USER_INPUT","created_at":"2026-12-11T12:45:00Z","content":"<USER_REQUEST>\nhello from agy\n</USER_REQUEST>"}`

// A conversation started in agy is found, read and resumed there, whether
// the app runs or not, and never through the app.
func TestCLIConversationsStayInTheCLI(t *testing.T) {
	ctx := context.Background()
	for _, appRunning := range []bool{false, true} {
		t.Run(fmt.Sprint("app running ", appRunning), func(t *testing.T) {
			if appRunning {
				fakeServer(t, map[string]string{idA: "CONVERSATION_RUN_STATE_IDLE"})
			} else {
				t.Setenv("PEERCHIRP_ANTIGRAVITY_HOME", t.TempDir())
			}
			home := cliHome(t)
			writeCLIConversation(t, home, idC)
			a := New()
			if !IsCLI(idC) || IsCLI(idA) {
				t.Fatal("IsCLI")
			}
			list, err := a.ListSessions(ctx, adapter.ListFilter{})
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, si := range list {
				if si.NativeID == idC {
					found = si.Preview == "hello from agy" && si.StateSource == cliClosed
				}
			}
			if !found {
				t.Fatalf("CLI conversation not listed: %+v", list)
			}
			si, err := a.GetSession(ctx, idC)
			if err != nil || si.Title != "hello from agy" {
				t.Fatalf("get: %+v %v", si, err)
			}
			if st, src, pid, err := a.LiveState(ctx, idC); st != protocol.SessionDormant || src != cliClosed || pid != 0 || err != nil {
				t.Fatalf("live state: %s %q %d %v", st, src, pid, err)
			}
			h, err := a.History(ctx, idC, "", 5)
			if err != nil || len(h.Items) != 1 || h.Items[0].Text != "hello from agy" {
				t.Fatalf("history: %+v %v", h, err)
			}
			if ok, why := a.Available(ctx, idC); ok || !strings.Contains(why, "agy") {
				t.Fatalf("available without agy: %v %q", ok, why)
			}
			useFakeAgy(t)
			if ok, _ := a.Available(ctx, idC); !ok {
				t.Fatal("not available with agy installed")
			}
			if ok, _ := a.Available(ctx, idA); ok != appRunning {
				t.Fatalf("an app conversation is available %v with the app running %v", ok, appRunning)
			}
			var seen string
			res := a.RunTurn(ctx, adapter.TurnRequest{NativeID: idC, Prompt: "ping", Cwd: t.TempDir()}, adapter.TurnObserver{Session: func(id string) { seen = id }})
			if res.Err != nil || !res.Delivered || !res.Completed || res.FinalText != "got: ping" || res.NativeID != idC || seen != idC {
				t.Fatalf("turn: %+v seen %q", res, seen)
			}
			res = a.RunTurn(ctx, adapter.TurnRequest{NativeID: idC, Prompt: "please fail"}, adapter.TurnObserver{})
			if res.Err == nil || !res.Delivered || res.Completed {
				t.Fatalf("a failed turn: %+v", res)
			}
			if _, err := a.Wake(ctx, idC, "x"); err == nil {
				t.Fatal("woke an agy window from outside")
			}
		})
	}
}

// A new conversation starts in agy only while the app is closed.
func TestNewConversationGoesToAgyWhenTheAppIsClosed(t *testing.T) {
	ctx := context.Background()
	t.Setenv("PEERCHIRP_ANTIGRAVITY_HOME", t.TempDir())
	cliHome(t)
	a := New()
	if ok, _ := a.Available(ctx, ""); ok {
		t.Fatal("a new conversation can start with neither the app nor agy")
	}
	useFakeAgy(t)
	if ok, _ := a.Available(ctx, ""); !ok {
		t.Fatal("a new conversation cannot start in agy")
	}
	var seen string
	res := a.RunTurn(ctx, adapter.TurnRequest{Prompt: "hi", New: &protocol.NewSessionSpec{Model: "flash"}}, adapter.TurnObserver{Session: func(id string) { seen = id }})
	if res.Err != nil || !res.Completed || res.NativeID == "" || seen != res.NativeID {
		t.Fatalf("new: %+v seen %q", res, seen)
	}
}

// A message too long for a Windows command line is refused, not cut.
func TestCLIRefusesAMessageTooLongForTheCommandLine(t *testing.T) {
	cliHome(t)
	useFakeAgy(t)
	res := New().runCLI(context.Background(), adapter.TurnRequest{NativeID: idC, Prompt: strings.Repeat("x", maxCLIPrompt+1)}, adapter.TurnObserver{})
	if res.Err == nil || res.Delivered {
		t.Fatalf("%+v", res)
	}
}

// An agy window holds the conversation's presence lock while it has it open:
// PeerChirp then leaves the turn to that window and never runs a second agy
// on it.
func TestAnOpenAgyWindowKeepsItsConversation(t *testing.T) {
	ctx := context.Background()
	t.Setenv("PEERCHIRP_ANTIGRAVITY_HOME", t.TempDir())
	home := cliHome(t)
	writeCLIConversation(t, home, idC)
	useFakeAgy(t)
	lock := filepath.Join(home, "presence", idC+".lock")
	if err := os.MkdirAll(filepath.Dir(lock), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	a := New()
	if st, _, _, _ := a.LiveState(ctx, idC); st != protocol.SessionDormant {
		t.Fatalf("a lock nobody holds: %s", st)
	}
	unlock, held, err := sysx.TryLock(lock)
	if err != nil || held {
		t.Fatal(held, err)
	}
	st, src, pid, err := a.LiveState(ctx, idC)
	if err != nil || st != protocol.SessionIdle || src != cliOpenSource || (runtime.GOOS == "windows" && pid != os.Getpid()) {
		t.Fatalf("open window: %s %q pid %d %v", st, src, pid, err)
	}
	res := a.RunTurn(ctx, adapter.TurnRequest{NativeID: idC, Prompt: "ping"}, adapter.TurnObserver{})
	if !errors.Is(res.Err, adapter.ErrOpenElsewhere) || res.Delivered {
		t.Fatalf("a turn ran beside the open window: %+v", res)
	}
	unlock()
	if st, _, _, _ := a.LiveState(ctx, idC); st != protocol.SessionDormant {
		t.Fatalf("after the window closed: %s", st)
	}
	if res := a.RunTurn(ctx, adapter.TurnRequest{NativeID: idC, Prompt: "ping"}, adapter.TurnObserver{}); res.Err != nil || !res.Completed {
		t.Fatalf("after the window closed: %+v", res)
	}
}

// A conversation deleted in agy keeps its brain folder; PeerChirp treats it
// as gone.
func TestADeletedAgyConversationIsGone(t *testing.T) {
	ctx := context.Background()
	t.Setenv("PEERCHIRP_ANTIGRAVITY_HOME", t.TempDir())
	home := cliHome(t)
	writeCLIConversation(t, home, idC)
	if err := os.Remove(filepath.Join(home, "conversations", idC+".db")); err != nil {
		t.Fatal(err)
	}
	a := New()
	if IsCLI(idC) {
		t.Fatal("still a CLI conversation")
	}
	if list, _ := a.ListSessions(ctx, adapter.ListFilter{}); len(list) != 0 {
		t.Fatalf("listed: %+v", list)
	}
	if _, err := a.GetSession(ctx, idC); !errors.Is(err, adapter.ErrNotFound) {
		t.Fatalf("get: %v", err)
	}
	if st, _, _, _ := a.LiveState(ctx, idC); st != protocol.SessionDeleted {
		t.Fatalf("state %s", st)
	}
}
