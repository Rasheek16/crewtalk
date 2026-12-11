package install

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRemoveLeftoversOnlyOurCopies(t *testing.T) {
	dir := t.TempDir()
	want := map[string]bool{
		"crewtalk.exe": true, "crewtalk.exe.old": false, "crewtalk.exe.1733812345.old": false,
		"crewtalkw.exe.old": false, "crewtalkw.exe.99.old": false,
		"notes.old": true, "other.exe.old": true, "crewtalk.db.old": true, "crewtalk.exe.bak": true,
	}
	for n := range want {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	RemoveLeftovers(filepath.Join(dir, "crewtalk.exe"))
	for n, keep := range want {
		_, err := os.Stat(filepath.Join(dir, n))
		if got := err == nil; got != keep {
			t.Errorf("%s present = %v, want %v", n, got, keep)
		}
	}
}
