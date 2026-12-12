// Package sysx holds small cross-platform process helpers.
package sysx

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// ResolveExe finds a native CLI. On Windows, npm installs .cmd shims whose
// argument parsing goes through cmd.exe; PeerChirp never runs those. It looks
// for the real executable the shim points at, using the glob patterns given
// relative to the shim's directory.
func ResolveExe(name, override string, shimTargets ...string) (string, error) {
	if override != "" {
		if p, err := exec.LookPath(override); err == nil {
			return absolute(p), nil
		}
		return "", &exec.Error{Name: override, Err: exec.ErrNotFound}
	}
	p, err := LookPath(name)
	if err != nil {
		return "", err
	}
	if runtime.GOOS != "windows" {
		return absolute(p), nil
	}
	ext := strings.ToLower(filepath.Ext(p))
	if ext == ".exe" || ext == ".com" {
		return absolute(p), nil
	}
	dir := filepath.Dir(p)
	for _, pattern := range shimTargets {
		matches, _ := filepath.Glob(filepath.Join(dir, filepath.FromSlash(pattern)))
		for _, m := range matches {
			if st, err := os.Stat(m); err == nil && !st.IsDir() {
				return absolute(m), nil
			}
		}
	}
	return "", &exec.Error{Name: name, Err: errShim}
}

// LookPath is exec.LookPath, except that under WSL it skips the Windows
// drives (/mnt/c/...) that WSL adds to PATH. An agent found there is the
// Windows installation: it keeps its sessions on the Windows side, under
// Windows paths, so the Linux build of PeerChirp cannot work with it. Install
// PeerChirp on Windows for Windows agents.
func LookPath(name string) (string, error) {
	if runtime.GOOS != "linux" || !inWSL() {
		return exec.LookPath(name)
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" || windowsDrive(dir) {
			continue
		}
		p := filepath.Join(dir, name)
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
			return p, nil
		}
	}
	return "", &exec.Error{Name: name, Err: exec.ErrNotFound}
}

func inWSL() bool {
	if os.Getenv("WSL_DISTRO_NAME") != "" {
		return true
	}
	b, _ := os.ReadFile("/proc/sys/kernel/osrelease")
	return bytes.Contains(bytes.ToLower(b), []byte("microsoft"))
}

// windowsDrive reports whether dir is on a Windows drive mounted by WSL,
// such as /mnt/c or /mnt/d/tools.
func windowsDrive(dir string) bool {
	rest, ok := strings.CutPrefix(dir, "/mnt/")
	return ok && len(rest) > 0 && rest[0] >= 'a' && rest[0] <= 'z' && (len(rest) == 1 || rest[1] == '/')
}

type shimError struct{}

func (shimError) Error() string {
	return "found only a script shim; set providers.<name>.command to the real executable"
}

var errShim = shimError{}

func absolute(p string) string {
	if a, err := filepath.Abs(p); err == nil {
		return a
	}
	return p
}

// Ancestors returns the parent chain of pid (nearest first), up to max steps.
func Ancestors(pid, max int) []ProcInfo {
	var out []ProcInfo
	seen := map[int]bool{}
	for i := 0; i < max && pid > 0 && !seen[pid]; i++ {
		seen[pid] = true
		pi, ok := Parent(pid)
		if !ok || pi.PID <= 0 {
			break
		}
		out = append(out, pi)
		pid = pi.PID
	}
	return out
}

// ProcInfo is a process id and its executable base name.
type ProcInfo struct {
	PID  int
	Name string
}

// Locked reports whether another process holds a lock on a lock file (an
// agent marking a session as open in one of its windows). It takes the lock
// for an instant and lets it go; a missing file is not locked.
func Locked(path string) bool {
	unlock, held, err := TryLock(path)
	if err != nil || held {
		return held
	}
	unlock()
	return false
}
