package sysx

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindowsDrive(t *testing.T) {
	for dir, want := range map[string]bool{
		"/mnt/c":                  true,
		"/mnt/c/Users/me/npm":     true,
		"/mnt/d/tools":            true,
		"/mnt/data/bin":           false,
		"/mnt/":                   false,
		"/usr/local/bin":          false,
		"/home/me/.local/bin":     false,
		"/home/me/mnt/c/whatever": false,
	} {
		if got := windowsDrive(dir); got != want {
			t.Errorf("windowsDrive(%q) = %v, want %v", dir, got, want)
		}
	}
}

func TestNewestSortsByVersion(t *testing.T) {
	dir := t.TempDir()
	for _, v := range []string{"2.1.38", "2.1.340", "2.1.337", "10.0.1"} {
		p := filepath.Join(dir, "anthropic.claude-code-"+v+"-win32-x64")
		os.MkdirAll(p, 0o755)
		os.WriteFile(filepath.Join(p, "claude"), []byte("x"), 0o755)
	}
	got := Newest(filepath.Join(dir, "anthropic.claude-code-*", "claude"))
	var order []string
	for _, p := range got {
		order = append(order, filepath.Base(filepath.Dir(p)))
	}
	want := []string{"anthropic.claude-code-10.0.1-win32-x64", "anthropic.claude-code-2.1.340-win32-x64", "anthropic.claude-code-2.1.337-win32-x64", "anthropic.claude-code-2.1.38-win32-x64"}
	if strings.Join(order, ",") != strings.Join(want, ",") {
		t.Fatalf("order %v", order)
	}
}

func TestFindExeFallsBackToPlaces(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	p := filepath.Join(t.TempDir(), "agent")
	os.WriteFile(p, []byte("x"), 0o755)
	got, err := FindExe("no-such-agent-cli", "", func() []string { return []string{filepath.Join(t.TempDir(), "missing"), p} })
	if err != nil || got != p {
		t.Fatalf("FindExe = %q, %v", got, err)
	}
	if _, err := FindExe("no-such-agent-cli", "also-missing", func() []string { return []string{p} }); err == nil {
		t.Fatal("a configured command was second-guessed")
	}
}
