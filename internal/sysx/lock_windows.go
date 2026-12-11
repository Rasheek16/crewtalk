//go:build windows

package sysx

import (
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

// TryLock takes an exclusive lock on an existing lock file without waiting.
// held is true when another process (or handle) holds it; otherwise unlock
// lets the lock go.
func TryLock(path string) (unlock func(), held bool, err error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, false, err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, 0, 0)
	if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return nil, true, nil // held open without sharing: as good as locked
	}
	if err != nil {
		return nil, false, err
	}
	ol := new(windows.Overlapped)
	if err := windows.LockFileEx(h, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, ^uint32(0), ^uint32(0), ol); err != nil {
		windows.CloseHandle(h)
		return nil, true, nil
	}
	return func() {
		_ = windows.UnlockFileEx(h, 0, ^uint32(0), ^uint32(0), ol)
		windows.CloseHandle(h)
	}, false, nil
}

var (
	rstrtmgr              = windows.NewLazySystemDLL("rstrtmgr.dll")
	procRmStartSession    = rstrtmgr.NewProc("RmStartSession")
	procRmRegisterResouce = rstrtmgr.NewProc("RmRegisterResources")
	procRmGetList         = rstrtmgr.NewProc("RmGetList")
	procRmEndSession      = rstrtmgr.NewProc("RmEndSession")
)

type rmUniqueProcess struct {
	PID       uint32
	StartTime windows.Filetime
}

type rmProcessInfo struct {
	Process          rmUniqueProcess
	AppName          [256]uint16
	ServiceShortName [64]uint16
	AppType          uint32
	AppStatus        uint32
	TSSessionID      uint32
	Restartable      int32
}

// Holders returns the processes that have a file open, from Windows'
// Restart Manager (what Windows uses to say which program is using a file).
// It never opens or locks the file. err is set when Windows cannot tell.
func Holders(path string) ([]int, error) {
	if err := procRmStartSession.Find(); err != nil {
		return nil, err
	}
	var session uint32
	var key [33]uint16
	if r, _, _ := procRmStartSession.Call(uintptr(unsafe.Pointer(&session)), 0, uintptr(unsafe.Pointer(&key[0]))); r != 0 {
		return nil, windows.Errno(r)
	}
	defer procRmEndSession.Call(uintptr(session))
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	names := []*uint16{name}
	if r, _, _ := procRmRegisterResouce.Call(uintptr(session), 1, uintptr(unsafe.Pointer(&names[0])), 0, 0, 0, 0); r != 0 {
		return nil, windows.Errno(r)
	}
	infos := make([]rmProcessInfo, 4)
	for range 3 {
		var needed, reasons uint32
		n := uint32(len(infos))
		r, _, _ := procRmGetList.Call(uintptr(session), uintptr(unsafe.Pointer(&needed)), uintptr(unsafe.Pointer(&n)),
			uintptr(unsafe.Pointer(&infos[0])), uintptr(unsafe.Pointer(&reasons)))
		switch r {
		case 0:
			pids := make([]int, 0, n)
			for _, in := range infos[:n] {
				pids = append(pids, int(in.Process.PID))
			}
			return pids, nil
		case uintptr(windows.ERROR_MORE_DATA):
			infos = make([]rmProcessInfo, needed+2)
		default:
			return nil, windows.Errno(r)
		}
	}
	return nil, errors.New("the list of processes kept changing")
}
