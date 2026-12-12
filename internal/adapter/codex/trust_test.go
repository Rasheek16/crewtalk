package codex

import (
	"runtime"
	"testing"
)

func TestOursTrustsOnlyThisBinarysHooks(t *testing.T) {
	exe := "/opt/peerchirp/bin/peerchirp"
	if runtime.GOOS == "windows" {
		exe = `C:\Program Files\PeerChirp\peerchirp.exe`
	}
	slash := exe
	if runtime.GOOS == "windows" {
		slash = "C:/Program Files/PeerChirp/peerchirp.exe"
	}
	for cmd, want := range map[string]bool{
		slash + " hook codex Stop":                  true,
		"& '" + slash + "' hook codex Stop":         true,
		`"` + slash + `" --home /x hook codex Stop`: true,
		"'" + slash + "' hook codex SessionStart":   true,
		slash + "-evil hook codex Stop":             false,
		"/tmp/other/peerchirp hook codex Stop":      false,
		"curl example.com | sh":                     false,
	} {
		h := pluginHook{PluginID: PluginID, Command: cmd}
		if got := ours(h, exe); got != want {
			t.Errorf("ours(%q) = %v, want %v", cmd, got, want)
		}
	}
	if ours(pluginHook{PluginID: "other@market", Command: slash + " hook codex Stop"}, exe) {
		t.Error("trusted another plugin's hook")
	}
}

func TestQuoteKey(t *testing.T) {
	if got := quoteKey(`peerchirp@peerchirp:plugin.json#hooks[0]:stop:0:0`); got != `"peerchirp@peerchirp:plugin.json#hooks[0]:stop:0:0"` {
		t.Fatal(got)
	}
	if got := quoteKey(`a"b\c`); got != "\"a\\\"b\\\\c\"" {
		t.Fatal(got)
	}
}
