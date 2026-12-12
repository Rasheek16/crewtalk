package codex

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Rasheek16/peerchirp/internal/adapter"
	"github.com/Rasheek16/peerchirp/internal/protocol"
)

func TestFolderName(t *testing.T) {
	for in, want := range map[string]string{
		"PeerChirp handshake from Claude Code": "peerchirp-handshake-from-claude-code",
		"  Ask: what's next?? ":                "ask-what-s-next",
		"":                                     "peerchirp",
		"日本語":                                  "peerchirp",
		"Review the parser, the lexer and the code generator today": "review-the-parser-the-lexer-and-the-code",
	} {
		if got := folderName(in); got != want {
			t.Errorf("folderName(%q) = %q, want %q", in, got, want)
		}
	}
}

// The folders the Codex app files under Chats, by its own rule.
func TestChatsFolder(t *testing.T) {
	for _, p := range []string{
		`C:\Users\x\Documents\Codex\2026-08-22\install-the-router`,
		`\\?\C:\Users\x\Documents\Codex\2026-06-18\hi`,
		`/Users/x/Documents/Codex/2026-12-11-peerchirp`,
	} {
		if !chatsFolder.MatchString(p) {
			t.Errorf("%s is a Chats folder", p)
		}
	}
	for _, p := range []string{
		`D:\code\project`,
		`C:\Users\x\Documents\Codex`,
		`C:\Users\x\Documents\Codex\2026-08-22\Upper-Case`,
		`C:\Users\x\Documents\Codex\notes\hi`,
	} {
		if chatsFolder.MatchString(p) {
			t.Errorf("%s is not a Chats folder", p)
		}
	}
}

func TestProjectlessFolder(t *testing.T) {
	docs := filepath.Join(t.TempDir(), "Documents")
	old := documentsDir
	documentsDir = func() string { return docs }
	t.Cleanup(func() { documentsDir = old })
	a := New()
	first, err := a.ProjectlessFolder("PeerChirp handshake")
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(docs, "Codex", time.Now().Format("2006-01-02"), "peerchirp-handshake")
	if first != want {
		t.Fatalf("got %s, want %s", first, want)
	}
	second, err := a.ProjectlessFolder("PeerChirp handshake")
	if err != nil || second != want+"-2" {
		t.Fatalf("second: %s, %v", second, err)
	}
	for _, p := range []string{first, second} {
		if st, err := os.Stat(p); err != nil || !st.IsDir() || !chatsFolder.MatchString(p) {
			t.Fatalf("%s: %v", p, err)
		}
	}
}

func TestOpenHints(t *testing.T) {
	a := New()
	chats := a.OpenHints(protocol.SessionInfo{NativeID: "t1", Cwd: `C:\Users\x\Documents\Codex\2026-12-11\hi`})
	if len(chats) != 2 || chats[0].How != "codex resume t1" || chats[1].How != "under Chats, or open the link" || chats[1].Link != "codex://threads/t1" {
		t.Fatalf("chats: %+v", chats)
	}
	project := a.OpenHints(protocol.SessionInfo{NativeID: "t2", Cwd: `D:\code\app`})
	if len(project) != 2 || project[1].Where != "Codex desktop app" || !strings.HasPrefix(project[1].How, "under the project for") {
		t.Fatalf("project: %+v", project)
	}
}

// The turn shape of thread/turns/list and thread/read.
func TestTurnReport(t *testing.T) {
	var turns []codexTurn
	raw := `[{"id":"t1","status":"failed","startedAt":1796997588,"error":{"message":"The 'gpt-5.5' model is not supported"}},{"id":"t2","status":"inProgress","startedAt":null,"error":null}]`
	if err := json.Unmarshal([]byte(raw), &turns); err != nil {
		t.Fatal(err)
	}
	r := turns[0].report()
	if r.ID != "t1" || r.Status != adapter.TurnFailed || r.StartedAt.Unix() != 1796997588 || r.Error != "The 'gpt-5.5' model is not supported" {
		t.Fatalf("%+v", r)
	}
	if r := turns[1].report(); r.Status != adapter.TurnInProgress || !r.StartedAt.IsZero() {
		t.Fatalf("%+v", r)
	}
}
