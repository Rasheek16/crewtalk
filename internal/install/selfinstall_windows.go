//go:build windows

package install

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// envKey is where Windows keeps the user's environment. Tests point it
// elsewhere.
var envKey = "Environment"

// InstallDir is where a double-clicked PeerChirp installs itself, as the
// PowerShell installer does: $PEERCHIRP_INSTALL_DIR, or
// %LOCALAPPDATA%\Programs\PeerChirp.
func InstallDir() string {
	if d := os.Getenv("PEERCHIRP_INSTALL_DIR"); d != "" {
		return d
	}
	return filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "PeerChirp")
}

// InstallSelf copies this PeerChirp (peerchirp.exe, and peerchirpw.exe when it
// sits beside it) into InstallDir and returns the installed peerchirp.exe.
// When exe already runs from there, nothing is copied. The caller stops the
// daemon first; agent sessions may still hold peerchirp.exe open, and
// Windows lets a file in use be renamed but not replaced, so an existing
// copy is moved aside.
func InstallSelf(exe string) (string, error) {
	dir := InstallDir()
	target := filepath.Join(dir, "peerchirp.exe")
	if strings.EqualFold(filepath.Clean(exe), filepath.Clean(target)) {
		return target, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	for _, name := range []string{"peerchirp.exe", "peerchirpw.exe"} {
		src := filepath.Join(filepath.Dir(exe), name)
		if _, err := os.Stat(src); err != nil {
			if name == "peerchirp.exe" {
				return "", err
			}
			continue
		}
		if err := replaceFile(src, filepath.Join(dir, name)); err != nil {
			return "", err
		}
	}
	return target, nil
}

func replaceFile(src, dst string) error {
	old := dst + ".old"
	_ = os.Remove(old)
	if _, err := os.Stat(dst); err == nil {
		if _, err := os.Stat(old); err == nil {
			// An earlier moved-aside copy still runs in an agent session:
			// use another name. RemoveLeftovers deletes both later.
			old = fmt.Sprintf("%s.%d.old", dst, time.Now().UnixNano())
		}
		if err := os.Rename(dst, old); err != nil {
			return err
		}
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	_ = os.Remove(old) // fails while the old copy is still running; harmless
	return nil
}

// AddToUserPath adds dir to the user PATH in the registry, keeping the
// value's type so entries such as %USERPROFILE%\bin stay unexpanded, and
// tells running programs the environment changed. It reports whether it
// changed anything.
func AddToUserPath(dir string) (bool, error) {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, envKey, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return false, err
	}
	defer k.Close()
	current, kind, err := k.GetStringValue("Path")
	if errors.Is(err, registry.ErrNotExist) {
		current, kind = "", registry.EXPAND_SZ
	} else if err != nil {
		return false, err
	}
	want := strings.TrimRight(dir, `\`)
	var entries []string
	for _, e := range strings.Split(current, ";") {
		if e == "" {
			continue
		}
		entries = append(entries, e)
		if x, err := registry.ExpandString(e); err == nil && strings.EqualFold(strings.TrimRight(x, `\`), want) {
			return false, nil
		}
	}
	value := strings.Join(append(entries, dir), ";")
	if kind == registry.SZ {
		err = k.SetStringValue("Path", value)
	} else {
		err = k.SetExpandStringValue("Path", value)
	}
	if err != nil {
		return false, err
	}
	if envKey == "Environment" {
		announceEnvironment()
	}
	return true, nil
}

var sendMessageTimeout = windows.NewLazySystemDLL("user32.dll").NewProc("SendMessageTimeoutW")

// announceEnvironment tells running programs, such as Explorer, that the
// user environment changed, so new terminals see the new PATH.
func announceEnvironment() {
	const hwndBroadcast, wmSettingChange, smtoAbortIfHung = 0xffff, 0x001a, 0x0002
	env, _ := windows.UTF16PtrFromString("Environment")
	var result uintptr
	sendMessageTimeout.Call(hwndBroadcast, wmSettingChange, 0, uintptr(unsafe.Pointer(env)), smtoAbortIfHung, 5000, uintptr(unsafe.Pointer(&result)))
}
