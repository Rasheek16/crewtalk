//go:build windows

// Command peerchirpw starts PeerChirp without opening a window. Windows runs
// it when the person signs in (peerchirp setup registers it): peerchirp.exe is
// a console program, and starting it directly would open a console window.
// It is built as a Windows GUI program (-ldflags -H=windowsgui) and passes
// its arguments, such as --home, on to `peerchirp.exe ... start`.
package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"
)

func main() {
	self, err := os.Executable()
	if err != nil {
		os.Exit(1)
	}
	cmd := exec.Command(filepath.Join(filepath.Dir(self), "peerchirp.exe"), append(os.Args[1:], "start")...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW, HideWindow: true}
	if err := cmd.Run(); err != nil {
		os.Exit(1)
	}
}
