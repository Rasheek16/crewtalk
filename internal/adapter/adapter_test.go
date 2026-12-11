package adapter

import "testing"

func TestScratchFolder(t *testing.T) {
	for _, p := range []string{
		`C:\Users\x\AppData\Local\Claude-Data\claude_abc\scratch-workspaces\u1\u2\scratch-2026-12-11-2787fc`,
		`\\?\C:\Users\x\AppData\Local\Claude-Data\claude_abc\scratch-workspaces\u1`,
		`/Users/x/Library/Application Support/Claude/scratch-workspaces/u1/u2`,
	} {
		if !ScratchFolder(p) {
			t.Errorf("%s is a scratch folder", p)
		}
	}
	for _, p := range []string{"", `D:\code\scratch-workspaces`, `C:\Users\x\Documents\Codex\2026-12-11\hi`, `/home/x/claude-notes`} {
		if ScratchFolder(p) {
			t.Errorf("%s is not a scratch folder", p)
		}
	}
}
