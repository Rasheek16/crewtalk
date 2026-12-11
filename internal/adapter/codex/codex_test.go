package codex

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLastSandbox(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		os.WriteFile(p, []byte(body), 0o600)
		return p
	}
	cases := map[string]string{
		`{"type":"turn_context","payload":{"sandbox_policy":{"type":"read-only"}}}` + "\n":                                                                                            "read-only",
		`{"type":"turn_context","payload":{"sandbox_policy":{"type":"read-only"}}}` + "\n" + `{"type":"turn_context","payload":{"sandbox_policy":{"type":"workspace-write"}}}` + "\n": "workspace-write",
		`{"type":"turn_context","payload":{"sandbox_policy":{"type":"danger-full-access"}}}`:                                                                                          "workspace-write",
		`{"type":"session_meta","payload":{}}` + "\n":                                                                                                                                 "",
	}
	i := 0
	for body, want := range cases {
		i++
		if got := lastSandbox(write(filepath.Base(t.Name())+string(rune('a'+i))+".jsonl", body)); got != want {
			t.Errorf("case %d: got %q, want %q", i, got, want)
		}
	}
	if got := lastSandbox(filepath.Join(dir, "missing.jsonl")); got != "" {
		t.Errorf("missing file: got %q", got)
	}
}
