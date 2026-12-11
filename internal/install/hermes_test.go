package install

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestHermesQuoting(t *testing.T) {
	if got := yamlDouble(`/opt/a "b"`); got != `"/opt/a \"b\""` {
		t.Errorf("yamlDouble = %s", got)
	}
	// The hook line is YAML single-quoted text holding a shlex word.
	// Checked against PyYAML and Python's shlex.split, which Hermes uses.
	exe := "/opt/it's $HOME/`x` \"q\"/crewtalk"
	if got := yamlSingle(shellWord(exe) + " hook hermes pre_llm_call"); got != "'\"/opt/it''s $HOME/`x` \\\"q\\\"/crewtalk\" hook hermes pre_llm_call'" {
		t.Errorf("hook command = %s", got)
	}
	if got := shellWord("D:/p/crewtalk.exe"); got != `"D:/p/crewtalk.exe"` {
		t.Errorf("plain path changed: %s", got)
	}
}

func TestHermesInstallKeepsUserConfig(t *testing.T) {
	t.Setenv("CREWTALK_HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "config.yaml")
	orig := "model:\n  default: \"x\"\nmcp_servers:\n    github:\n      command: npx\n# trailing comment\n"
	os.WriteFile(path, []byte(orig), 0o600)
	if err := addHermes(path, `C:\tools\crewtalk.exe`); err != nil {
		t.Fatal(err)
	}
	if err := addHermes(path, `C:\tools\crewtalk.exe`); err != nil { // idempotent
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	s := string(b)
	// Windows paths are written with forward slashes; elsewhere a backslash
	// is part of the file name and must be escaped in YAML.
	want := "    crewtalk:\n      command: \"C:/tools/crewtalk.exe\""
	if runtime.GOOS != "windows" {
		want = "    crewtalk:\n      command: \"C:\\\\tools\\\\crewtalk.exe\""
	}
	if strings.Count(s, "crewtalk:begin") != 1 || !strings.Contains(s, want) || !strings.Contains(s, "${HERMES_SESSION_ID}") {
		t.Fatalf("unexpected config:\n%s", s)
	}
	if !strings.Contains(s, "    github:\n      command: npx") || !strings.Contains(s, "default: \"x\"") {
		t.Fatalf("user config lost:\n%s", s)
	}
	if err := removeHermes(path); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(path)
	if string(b) != orig {
		t.Fatalf("uninstall did not restore the file:\n%q\nwant\n%q", b, orig)
	}
}

func TestHermesInstallCreatesSectionAndRespectsUserEntry(t *testing.T) {
	t.Setenv("CREWTALK_HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := addHermes(path, "crewtalk"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(b), "# crewtalk:begin") || !strings.Contains(string(b), "\nmcp_servers:\n  crewtalk:\n") {
		t.Fatalf("got:\n%s", b)
	}
	user := "mcp_servers:\n  crewtalk:\n    command: mine\n"
	os.WriteFile(path, []byte(user), 0o600)
	if err := addHermes(path, "crewtalk"); err == nil {
		t.Fatal("a user-written crewtalk entry must not be replaced")
	}
	if b, _ := os.ReadFile(path); string(b) != user {
		t.Fatal("user entry modified")
	}
}

func TestHermesHooksBlock(t *testing.T) {
	t.Setenv("CREWTALK_HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "config.yaml")
	orig := "model:\n  default: x\n"
	os.WriteFile(path, []byte(orig), 0o600)
	for i := 0; i < 2; i++ {
		if err := addHermes(path, "D:/p/crewtalk.exe"); err != nil {
			t.Fatal(err)
		}
		if err := addHermesHooks(path, "D:/p/crewtalk.exe"); err != nil {
			t.Fatal(err)
		}
	}
	b, _ := os.ReadFile(path)
	s := string(b)
	if strings.Count(s, "\nhooks:") != 1 || strings.Count(s, "crewtalk:begin") != 2 || !strings.Contains(s, `- command: '"D:/p/crewtalk.exe" hook hermes pre_llm_call'`) {
		t.Fatalf("unexpected:\n%s", s)
	}
	if err := removeHermes(path); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(path)
	if string(b) != orig {
		t.Fatalf("uninstall left:\n%q", b)
	}
	user := "hooks:\n  pre_llm_call:\n    - command: mine\n"
	os.WriteFile(path, []byte(user), 0o600)
	if err := addHermesHooks(path, "crewtalk"); err == nil {
		t.Fatal("must not add a second hooks section")
	}
	if b, _ := os.ReadFile(path); string(b) != user {
		t.Fatal("user hooks modified")
	}
}
