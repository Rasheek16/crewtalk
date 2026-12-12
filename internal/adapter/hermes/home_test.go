package hermes

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestHomeFromConfigPath(t *testing.T) {
	abs := filepath.Join(t.TempDir(), "hermes", "config.yaml")
	for out, want := range map[string]string{
		abs + "\n":                          filepath.Dir(abs),
		"Update available\n" + abs + "\r\n": filepath.Dir(abs),
		"config.yaml\n":                     "",
		"":                                  "",
	} {
		if got := homeFromConfigPath(out); got != want {
			t.Errorf("homeFromConfigPath(%q) = %q, want %q", out, got, want)
		}
	}
}

// Without HERMES_HOME, Home is what the installed Hermes reports; with no
// Hermes to ask, it is the folder Hermes would pick from what is on disk.
func TestHomeAsksHermes(t *testing.T) {
	t.Setenv("HERMES_HOME", "")
	t.Setenv("PEERCHIRP_HOME", t.TempDir())
	asked := filepath.Join(t.TempDir(), "asked")
	exe := filepath.Join(t.TempDir(), "hermes.exe")
	os.WriteFile(exe, []byte("x"), 0o700)
	cfg := `{"providers":{"hermes":{"enabled":true,"command":` + quote(exe) + `}}}`
	os.WriteFile(filepath.Join(os.Getenv("PEERCHIRP_HOME"), "config.json"), []byte(cfg), 0o600)

	oldAsk, oldHomes := askHome, homes
	t.Cleanup(func() { askHome, homes = oldAsk, oldHomes })
	calls := 0
	askHome = func(string) (string, error) { calls++; return asked, nil }
	homes = &homeCache{}
	if got := Home(); got != asked || Home() != asked || calls != 1 {
		t.Fatalf("Home() = %q after %d calls", got, calls)
	}
	t.Setenv("HERMES_HOME", "/set")
	if Home() != "/set" {
		t.Fatal("HERMES_HOME comes first")
	}
}

func TestDefaultHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	local := t.TempDir()
	t.Setenv("LOCALAPPDATA", local)
	legacy := filepath.Join(home, ".hermes")
	if got := defaultHome(); got != legacy {
		t.Fatalf("defaultHome() = %q, want %q", got, legacy)
	}
	os.MkdirAll(filepath.Join(local, "hermes"), 0o700)
	os.WriteFile(filepath.Join(local, "hermes", "config.yaml"), []byte("x"), 0o600)
	want := legacy
	if runtime.GOOS == "windows" {
		want = filepath.Join(local, "hermes")
	}
	if got := defaultHome(); got != want {
		t.Fatalf("defaultHome() = %q, want %q", got, want)
	}
}

func quote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
