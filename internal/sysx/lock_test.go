package sysx

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

// A lock another handle holds is seen as held, with this process as the
// holder; once let go it is free, and probing it does not keep it.
func TestLockedAndHolders(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.lock")
	if Locked(p) {
		t.Fatal("a missing file is locked")
	}
	if err := os.WriteFile(p, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if Locked(p) || Locked(p) {
		t.Fatal("a file nobody locks is locked (or a probe kept the lock)")
	}
	unlock, held, err := TryLock(p)
	if err != nil || held {
		t.Fatalf("TryLock: held %v err %v", held, err)
	}
	if !Locked(p) {
		t.Fatal("a held lock is not seen")
	}
	if _, held, _ := TryLock(p); !held {
		t.Fatal("a second lock was granted")
	}
	h, err := Holders(p)
	if (runtime.GOOS == "windows" || err == nil) && !slices.Contains(h, os.Getpid()) {
		t.Fatalf("holders %v (%v) do not include this process %d", h, err, os.Getpid())
	}
	unlock()
	if Locked(p) {
		t.Fatal("a released lock is still held")
	}
	if h, err := Holders(p); err == nil && len(h) != 0 {
		t.Fatalf("holders after the file was closed: %v", h)
	}
}
