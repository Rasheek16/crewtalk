//go:build windows

package sysx

import (
	"os/exec"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// Alive reports whether a process with this pid is running.
func Alive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == 259 // STILL_ACTIVE
}

// Parent returns the parent of pid.
func Parent(pid int) (ProcInfo, bool) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return ProcInfo{}, false
	}
	defer windows.CloseHandle(snap)
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	names := map[uint32]string{}
	parents := map[uint32]uint32{}
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		names[e.ProcessID] = windows.UTF16ToString(e.ExeFile[:])
		parents[e.ProcessID] = e.ParentProcessID
	}
	pp, ok := parents[uint32(pid)]
	if !ok {
		return ProcInfo{}, false
	}
	return ProcInfo{PID: int(pp), Name: strings.ToLower(names[pp])}, true
}

// Detach configures cmd to outlive its parent with no console window.
func Detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS | windows.CREATE_NO_WINDOW,
		HideWindow:    true,
	}
}

// Background configures a child so it never opens a console window.
func Background(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NO_WINDOW,
		HideWindow:    true,
	}
}

// Terminate stops a process.
func Terminate(pid int) error {
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	return windows.TerminateProcess(h, 1)
}

// FindByName returns the pids of running processes whose image is name.exe.
func FindByName(name string) []int {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	var pids []int
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		exe := strings.ToLower(windows.UTF16ToString(e.ExeFile[:]))
		if exe == strings.ToLower(name) || exe == strings.ToLower(name)+".exe" {
			pids = append(pids, int(e.ProcessID))
		}
	}
	return pids
}

// Documents returns the person's Documents folder, as Windows' known-folder
// setting names it (it may be moved, to OneDrive for instance).
func Documents() string {
	if p, err := windows.KnownFolderPath(windows.FOLDERID_Documents, 0); err == nil && p != "" {
		return p
	}
	return HomeFile("Documents")
}

// OpenLink opens an app's link (claude://, codex://) with the app that
// registered it.
func OpenLink(link string) error {
	cmd := exec.Command("rundll32", "url.dll,FileProtocolHandler", link)
	return cmd.Start()
}

// LinkHandler reports whether an app registered itself for scheme:// links.
// macApps names the app bundles to look for on macOS; Windows needs none.
func LinkHandler(scheme string, macApps ...string) bool {
	k, err := registry.OpenKey(registry.CLASSES_ROOT, scheme, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	_, _, err = k.GetStringValue("URL Protocol")
	return err == nil
}
