package install

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRemoveLeftoversOnlyOurCopies(t *testing.T) {
	dir := t.TempDir()
	want := map[string]bool{
		"peerchirp.exe": true, "peerchirp.exe.old": false, "peerchirp.exe.1733812345.old": false,
		"peerchirpw.exe.old": false, "peerchirpw.exe.99.old": false,
		"notes.old": true, "other.exe.old": true, "peerchirp.db.old": true, "peerchirp.exe.bak": true,
	}
	for n := range want {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	RemoveLeftovers(filepath.Join(dir, "peerchirp.exe"))
	for n, keep := range want {
		_, err := os.Stat(filepath.Join(dir, n))
		if got := err == nil; got != keep {
			t.Errorf("%s present = %v, want %v", n, got, keep)
		}
	}
}
