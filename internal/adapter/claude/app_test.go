package claude

import (
	"os"
	"path/filepath"
	"testing"
)

// The Claude desktop app leaves out sessions started with claude -p, or
// that claim another surface; it lists terminal sessions and those it has a
// record of, and one the person removed stays out.
func TestMissingFromAppAndAddToApp(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	proj := filepath.Join(dir, "projects", "D--code-app")
	records := filepath.Join(t.TempDir(), "claude-code-sessions")
	os.MkdirAll(proj, 0o700)
	os.MkdirAll(filepath.Join(records, "acct", "org"), 0o700)
	const (
		script   = "5c1e9a40-2b7d-4e8f-9a61-0d3b7c2e4f18"
		person   = "6d2f8b51-3c8e-4f90-8b72-1e4c8d3f5a29"
		borrowed = "7e3a9c62-4d9f-4a01-9c83-2f5d9e4a6b3a"
		imported = "8f4b0d73-5e0a-4b12-8d94-3a6e0f5b7c4b"
		removed  = "9a5c1e84-6f1b-4c23-9ea5-4b7f1a6c8d5c"
	)
	write := func(id, entrypoint string) {
		os.WriteFile(filepath.Join(proj, id+".jsonl"), []byte(`{"type":"queue-operation","operation":"enqueue"}
{"type":"user","entrypoint":"`+entrypoint+`","message":{"role":"user","content":"hi"}}
`), 0o600)
	}
	write(script, "sdk-cli")
	write(person, "cli")
	write(borrowed, "claude-desktop")
	write(imported, "sdk-cli")
	write(removed, "sdk-cli")
	os.WriteFile(filepath.Join(records, "acct", "org", "local_1.json"), []byte(`{"sessionId":"local_1","cliSessionId":"`+imported+`","isArchived":false}`), 0o600)
	os.WriteFile(filepath.Join(proj, removed+".desktop-released.json"), []byte(`{}`), 0o600)

	oldApp, oldOpen, oldDirs := desktopApp, openLink, appRecordDirs
	t.Cleanup(func() { desktopApp, openLink, appRecordDirs = oldApp, oldOpen, oldDirs })
	installed := true
	desktopApp = func() bool { return installed }
	appRecordDirs = func() []string { return []string{records} }
	var opened []string
	openLink = func(link string) error { opened = append(opened, link); return nil }

	a := New()
	for id, want := range map[string]bool{script: true, borrowed: true, person: false, imported: false, removed: false,
		"0f0f0f0f-0000-4000-8000-000000000000": false} {
		if got := a.MissingFromApp(id); got != want {
			t.Errorf("MissingFromApp(%s) = %v", id, got)
		}
	}
	if !a.InApp(imported) || a.InApp(script) {
		t.Error("InApp reads the app's records")
	}
	installed = false
	if a.MissingFromApp(script) {
		t.Error("no desktop app, nothing to add to")
	}
	if err := a.AddToApp(script); err != nil || len(opened) != 1 || opened[0] != "claude://resume?session="+script {
		t.Fatalf("opened %q, %v", opened, err)
	}
	if err := a.AddToApp("not-a-uuid&x=1"); err == nil || len(opened) != 1 {
		t.Fatalf("a bad id was opened: %q", opened)
	}
}
