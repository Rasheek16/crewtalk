package claude

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTitleSkipsSlashCommandMarkup(t *testing.T) {
	lines := []string{
		`{"type":"user","isMeta":true,"sessionId":"s","cwd":"/w","timestamp":"2026-12-10T05:00:00Z","message":{"role":"user","content":"<local-command-caveat>The command below was run directly</local-command-caveat>"}}`,
		`{"type":"user","sessionId":"s","cwd":"/w","timestamp":"2026-12-10T05:00:01Z","message":{"role":"user","content":"<command-name>/model</command-name>"}}`,
		`{"type":"user","sessionId":"s","cwd":"/w","timestamp":"2026-12-10T05:00:02Z","message":{"role":"user","content":"<local-command-stdout>Set model</local-command-stdout>"}}`,
		`{"type":"user","sessionId":"s","cwd":"/w","timestamp":"2026-12-10T05:00:03Z","message":{"role":"user","content":"Fix the login bug"}}`,
	}
	fn := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(fn, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	si, err := New().infoForFile(fn)
	if err != nil {
		t.Fatal(err)
	}
	if si.Title != "Fix the login bug" || si.Preview != "Fix the login bug" {
		t.Fatalf("title %q, preview %q", si.Title, si.Preview)
	}
}

func TestVersionAtLeast(t *testing.T) {
	for _, c := range []struct {
		v  string
		ok bool
	}{{"2.1.337 (Claude Code)", true}, {"2.1.400", true}, {"2.2.0", true}, {"2.1.336 (Claude Code)", false}, {"1.9.999", false}, {"garbage", false}} {
		if got := versionAtLeast(c.v, WakeMinVersion); got != c.ok {
			t.Errorf("versionAtLeast(%q) = %v", c.v, got)
		}
	}
}

// The wait hook reads the running Claude Code's version from the session's
// transcript, so an update in progress cannot make it give up.
func TestTranscriptVersion(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s.jsonl")
	big := strings.Repeat("x", 2<<20)
	content := `{"type":"user","version":"2.1.330"}` + "\n" +
		`{"type":"api-request-blob","blob":"` + big + `"}` + "\n" +
		`{"type":"assistant","version":"2.1.337"}` + "\n" +
		`{"type":"last-prompt"}` + "\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if v, ok := TranscriptVersion(path); !ok || v != "2.1.337" {
		t.Fatalf("got %q, %v", v, ok)
	}
	if !SessionSupportsWake(context.Background(), path) {
		t.Fatal("2.1.337 runs the wait hook")
	}
	old := filepath.Join(dir, "old.jsonl")
	_ = os.WriteFile(old, []byte(`{"type":"user","version":"2.1.336"}`+"\n"), 0o600)
	if SessionSupportsWake(context.Background(), old) {
		t.Fatal("2.1.336 does not run the wait hook")
	}
	if _, ok := TranscriptVersion(filepath.Join(dir, "missing.jsonl")); ok {
		t.Fatal("a missing transcript has no version")
	}
}
