//go:build !windows

package sysx

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

// TryLock takes an exclusive lock on an existing lock file without waiting.
// held is true when another process (or open file) holds it; otherwise
// unlock lets the lock go.
func TryLock(path string) (unlock func(), held bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if err == syscall.EWOULDBLOCK {
			return nil, true, nil
		}
		return nil, false, err
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}, false, nil
}

// Holders returns the processes that have a file open, from lsof. It never
// opens or locks the file. err is set when lsof is not installed.
func Holders(path string) ([]int, error) {
	lsof, err := exec.LookPath("lsof")
	if err != nil {
		return nil, err
	}
	// lsof exits 1 when no process has the file open.
	out, _ := exec.Command(lsof, "-t", "--", path).Output()
	var pids []int
	for _, f := range strings.Fields(string(out)) {
		if pid, err := strconv.Atoi(f); err == nil {
			pids = append(pids, pid)
		}
	}
	return pids, nil
}
