package install

import (
	"os"
	"path/filepath"
)

// RemoveLeftovers deletes the copies an update moved aside next to exe:
// peerchirp.exe.old and peerchirpw.exe.old, or peerchirp.exe.<n>.old when an
// earlier one was still in use. Windows lets a running program be renamed
// but not deleted, so an update leaves them while an agent session still
// runs the old copy; this removes them once nothing uses them. It touches
// only those names, and a copy still in use is left for a later pass.
func RemoveLeftovers(exe string) {
	dir := filepath.Dir(exe)
	for _, name := range []string{"peerchirp.exe", "peerchirpw.exe"} {
		for _, pattern := range []string{name + ".old", name + ".*.old"} {
			matches, _ := filepath.Glob(filepath.Join(dir, pattern))
			for _, m := range matches {
				_ = os.Remove(m)
			}
		}
	}
}
