package protocol

import "testing"

func TestParseUID(t *testing.T) {
	good := map[string]Address{
		"claude:6bf1a5c0-7e22-4628-974e-1442716f08f4": {"claude", "6bf1a5c0-7e22-4628-974e-1442716f08f4"},
		"Codex:019b2c4e-7a10-7d3f-8e52-1c6a9f0b4d27":  {"codex", "019b2c4e-7a10-7d3f-8e52-1c6a9f0b4d27"},
	}
	for in, want := range good {
		got, err := ParseUID(in)
		if err != nil || got != want {
			t.Errorf("ParseUID(%q) = %v, %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "claude", "claude:", ":abc", "claude:--resume", "claude:../x", "claude:a b", "Claude Code:abc"} {
		if _, err := ParseUID(bad); err == nil {
			t.Errorf("ParseUID(%q) accepted", bad)
		}
	}
}

func TestStates(t *testing.T) {
	if !DeliveryDelivered.Terminal() || DeliveryQueued.Terminal() {
		t.Fatal("terminal states wrong")
	}
	if !SessionIdle.Open() || SessionDormant.Open() {
		t.Fatal("open states wrong")
	}
}

func TestCleanTitle(t *testing.T) {
	env := "<peerchirp-message id=\"msg_1\" conversation=\"conv_1\" from=\"claude:a\">\nFrom: claude:a (\"x\")\nSuggest one name for a pet turtle.\n</peerchirp-message>\n\n[PeerChirp] ..."
	if got := CleanTitle(env); got != "via PeerChirp: Suggest one name for a pet turtle." {
		t.Fatalf("CleanTitle = %q", got)
	}
	// A title cut short by the agent still reads well.
	if got := CleanTitle(`<peerchirp-message id="msg_2302418e2e807d86ff32eb9e" conversation="conv_4b72e29f1e7…`); got != "via PeerChirp" {
		t.Fatalf("CleanTitle = %q", got)
	}
	if got := CleanTitle("Fix the login bug"); got != "Fix the login bug" {
		t.Fatalf("an ordinary title changed: %q", got)
	}
}
