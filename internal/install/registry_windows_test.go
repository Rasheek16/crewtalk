//go:build windows

package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows/registry"
)

// testKey stands in for the real Run and Environment keys.
const testKey = `Software\CrewtalkTest`

func useTestKeys(t *testing.T) {
	t.Helper()
	savedRun, savedEnv := runKey, envKey
	runKey, envKey = testKey+`\Run`, testKey+`\Environment`
	t.Cleanup(func() {
		runKey, envKey = savedRun, savedEnv
		registry.DeleteKey(registry.CURRENT_USER, testKey+`\Run`)
		registry.DeleteKey(registry.CURRENT_USER, testKey+`\Environment`)
		registry.DeleteKey(registry.CURRENT_USER, testKey)
	})
}

func TestAutostartUsesTheWindowlessLauncher(t *testing.T) {
	useTestKeys(t)
	t.Setenv("CREWTALK_HOME", "")
	dir := t.TempDir()
	exe := filepath.Join(dir, "crewtalk.exe")
	if _, err := EnableAutostart(exe); err == nil {
		t.Fatal("enabled without crewtalkw.exe beside crewtalk.exe")
	}
	os.WriteFile(filepath.Join(dir, "crewtalkw.exe"), []byte("x"), 0o755)
	if _, err := EnableAutostart(exe); err != nil {
		t.Fatal(err)
	}
	k, _ := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	v, _, err := k.GetStringValue(runValue)
	k.Close()
	if err != nil || v != `"`+filepath.Join(dir, "crewtalkw.exe")+`"` {
		t.Fatalf("Run value = %q, %v", v, err)
	}
	if !AutostartEnabled() {
		t.Fatal("not reported enabled")
	}
	if err := DisableAutostart(); err != nil || AutostartEnabled() {
		t.Fatalf("not removed: %v", err)
	}
	if err := DisableAutostart(); err != nil {
		t.Fatalf("removing twice: %v", err)
	}
}

func TestAddToUserPathKeepsEntriesAndType(t *testing.T) {
	useTestKeys(t)
	k, _, err := registry.CreateKey(registry.CURRENT_USER, envKey, registry.SET_VALUE|registry.QUERY_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	k.SetExpandStringValue("Path", `%USERPROFILE%\bin;C:\Tools`)
	k.Close()
	dir := `C:\Users\someone\AppData\Local\Programs\Crewtalk`
	if added, err := AddToUserPath(dir); err != nil || !added {
		t.Fatalf("added=%v err=%v", added, err)
	}
	if added, err := AddToUserPath(dir + `\`); err != nil || added {
		t.Fatalf("added twice: %v %v", added, err)
	}
	k, _ = registry.OpenKey(registry.CURRENT_USER, envKey, registry.QUERY_VALUE)
	v, kind, _ := k.GetStringValue("Path")
	k.Close()
	if kind != registry.EXPAND_SZ || !strings.HasPrefix(v, `%USERPROFILE%\bin;C:\Tools;`) || !strings.HasSuffix(v, dir) {
		t.Fatalf("Path = %q (type %d)", v, kind)
	}
}

func TestInstallSelfCopiesBothProgramsAndMovesTheOldAside(t *testing.T) {
	src := t.TempDir()
	os.WriteFile(filepath.Join(src, "crewtalk.exe"), []byte("new"), 0o755)
	os.WriteFile(filepath.Join(src, "crewtalkw.exe"), []byte("neww"), 0o755)
	dst := t.TempDir()
	t.Setenv("CREWTALK_INSTALL_DIR", dst)
	os.WriteFile(filepath.Join(dst, "crewtalk.exe"), []byte("old"), 0o755)
	got, err := InstallSelf(filepath.Join(src, "crewtalk.exe"))
	if err != nil || got != filepath.Join(dst, "crewtalk.exe") {
		t.Fatalf("InstallSelf = %q, %v", got, err)
	}
	for name, want := range map[string]string{"crewtalk.exe": "new", "crewtalkw.exe": "neww"} {
		if b, _ := os.ReadFile(filepath.Join(dst, name)); string(b) != want {
			t.Fatalf("%s = %q", name, b)
		}
	}
	if again, err := InstallSelf(got); err != nil || again != got {
		t.Fatalf("running from the install folder: %q %v", again, err)
	}
}

// A second update while an agent session still runs the copy the first
// update moved aside: crewtalk.exe.old cannot be deleted, so the current
// copy goes aside under another name, and the cleanup takes both later.
func TestInstallSelfWhileTheMovedAsideCopyStillRuns(t *testing.T) {
	src := t.TempDir()
	os.WriteFile(filepath.Join(src, "crewtalk.exe"), []byte("v3"), 0o755)
	dst := t.TempDir()
	t.Setenv("CREWTALK_INSTALL_DIR", dst)
	os.WriteFile(filepath.Join(dst, "crewtalk.exe"), []byte("v2"), 0o755)
	os.WriteFile(filepath.Join(dst, "crewtalk.exe.old"), []byte("v1"), 0o755)
	held, err := os.Open(filepath.Join(dst, "crewtalk.exe.old")) // Go opens without delete sharing, like a running program
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dst, "crewtalk.exe.old")); err == nil {
		t.Skip("this file system lets an open file be deleted; nothing to test")
	}
	if _, err := InstallSelf(filepath.Join(src, "crewtalk.exe")); err != nil {
		t.Fatalf("InstallSelf: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(dst, "crewtalk.exe")); string(b) != "v3" {
		t.Fatalf("crewtalk.exe = %q", b)
	}
	held.Close()
	RemoveLeftovers(filepath.Join(dst, "crewtalk.exe"))
	left, _ := filepath.Glob(filepath.Join(dst, "*"))
	if len(left) != 1 {
		t.Fatalf("after cleanup: %v", left)
	}
}
