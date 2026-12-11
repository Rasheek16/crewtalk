//go:build !windows

package sysx

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

// Alive reports whether a process with this pid is running.
func Alive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}

// Parent returns the parent of pid.
func Parent(pid int) (ProcInfo, bool) {
	if b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat"); err == nil {
		s := string(b)
		// Format: pid (comm) state ppid ...
		r := strings.LastIndex(s, ")")
		if r > 0 {
			fields := strings.Fields(s[r+1:])
			if len(fields) > 1 {
				pp, _ := strconv.Atoi(fields[1])
				return ProcInfo{PID: pp, Name: procName(pp)}, pp > 0
			}
		}
	}
	out, err := exec.Command("ps", "-o", "ppid=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return ProcInfo{}, false
	}
	pp, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	return ProcInfo{PID: pp, Name: procName(pp)}, pp > 0
}

func procName(pid int) string {
	if b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/comm"); err == nil {
		return strings.ToLower(strings.TrimSpace(string(b)))
	}
	out, err := exec.Command("ps", "-o", "comm=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return ""
	}
	return strings.ToLower(filepath.Base(strings.TrimSpace(string(out))))
}

// Detach configures cmd to outlive its parent.
func Detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

// Background is a no-op on Unix.
func Background(cmd *exec.Cmd) {}

// Terminate stops a process.
func Terminate(pid int) error {
	return syscall.Kill(pid, syscall.SIGTERM)
}

// FindByName returns the pids of running processes whose program (or, for a
// script, the script run by its interpreter) is named name.
func FindByName(name string) []int {
	out, err := exec.Command("ps", "-axo", "pid=,args=").Output()
	if err != nil {
		return nil
	}
	var pids []int
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		pid, err := strconv.Atoi(f[0])
		if err != nil {
			continue
		}
		for _, arg := range f[1:min(len(f), 3)] {
			if strings.EqualFold(filepath.Base(arg), name) {
				pids = append(pids, pid)
				break
			}
		}
	}
	return pids
}

// AppPackageDirs finds Microsoft Store apps; there are none outside Windows.
func AppPackageDirs(prefix string) []string { return nil }

// OwnConsole reports a double-click start, which only Windows has.
func OwnConsole() bool { return false }

// Documents returns the person's Documents folder.
func Documents() string { return HomeFile("Documents") }

// OpenLink opens an app's link (claude://, codex://) with the app that
// registered it.
func OpenLink(link string) error {
	opener := "xdg-open"
	if runtime.GOOS == "darwin" {
		opener = "open"
	}
	return exec.Command(opener, link).Start()
}

// LinkHandler reports whether an app registered itself for scheme:// links:
// on macOS, whether one of macApps is installed; elsewhere, whether
// xdg-mime names a handler.
func LinkHandler(scheme string, macApps ...string) bool {
	if runtime.GOOS == "darwin" {
		for _, a := range macApps {
			for _, dir := range []string{"/Applications", HomeFile("Applications")} {
				if st, err := os.Stat(filepath.Join(dir, a)); err == nil && st.IsDir() {
					return true
				}
			}
		}
		return false
	}
	out, err := exec.Command("xdg-mime", "query", "default", "x-scheme-handler/"+scheme).Output()
	return err == nil && strings.TrimSpace(string(out)) != ""
}
