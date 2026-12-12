package antigravity

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Rasheek16/peerchirp/internal/protocol"
)

// step is one line of a conversation's transcript.
type step struct {
	Index     int    `json:"step_index"`
	Source    string `json:"source"`
	Type      string `json:"type"`
	Status    string `json:"status"`
	CreatedAt string `json:"created_at"`
	Content   string `json:"content"`
}

// transcriptPath is where Antigravity keeps a conversation's transcript
// (the hooks' transcriptPath): in the app's folder, or the CLI's for a
// conversation started in agy.
func transcriptPath(id string) (string, error) {
	p, err := transcriptIn(Home(), id)
	if err == nil {
		return p, nil
	}
	return transcriptIn(CLIHome(), id)
}

// transcriptIn finds a conversation's transcript under one front end's
// folder; transcript.jsonl is the older name.
func transcriptIn(home, id string) (string, error) {
	if err := protocol.ValidateNativeID(id); err != nil {
		return "", err
	}
	dir := filepath.Join(home, "brain", id, ".system_generated", "logs")
	for _, name := range []string{"transcript_full.jsonl", "transcript.jsonl"} {
		p := filepath.Join(dir, name)
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	return "", os.ErrNotExist
}

// readSteps reads a transcript. A line still being written is skipped.
func readSteps(id string, max int) ([]step, error) {
	p, err := transcriptPath(id)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return parseSteps(f, max), nil
}

func parseSteps(r io.Reader, max int) []step {
	var out []step
	br := bufio.NewReaderSize(r, 1<<20)
	for max <= 0 || len(out) < max {
		line, err := br.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			var s step
			if json.Unmarshal(line, &s) == nil && s.Type != "" {
				out = append(out, s)
			}
		}
		if err != nil {
			break
		}
	}
	return out
}

func (s step) at() *time.Time {
	t, err := time.Parse(time.RFC3339Nano, s.CreatedAt)
	if err != nil {
		return nil
	}
	t = t.UTC()
	return &t
}

// text is what the step says, without Antigravity's wrappers, and the role it
// has in PeerChirp's history; ok is false for steps that are not messages
// (tool calls and their output).
func (s step) text() (role, text string, ok bool) {
	switch s.Type {
	case "USER_INPUT":
		return "user", userRequest(s.Content), strings.TrimSpace(s.Content) != ""
	case "PLANNER_RESPONSE":
		t := strings.TrimSpace(s.Content)
		return "assistant", t, t != ""
	case "SYSTEM_MESSAGE":
		t := systemMessage(s.Content)
		return "system", t, t != ""
	}
	return "", "", false
}

// userRequest takes the person's words out of a USER_INPUT step:
// <USER_REQUEST>...</USER_REQUEST> followed by metadata Antigravity adds.
func userRequest(c string) string {
	if _, rest, ok := strings.Cut(c, "<USER_REQUEST>"); ok {
		if req, _, ok := strings.Cut(rest, "</USER_REQUEST>"); ok {
			return strings.TrimSpace(req)
		}
	}
	return strings.TrimSpace(c)
}

// systemMessage takes the text out of a system message step. Messages sent
// with agentapi read "[Message] timestamp=... sender=... priority=...
// content=<text>" inside <SYSTEM_MESSAGE> tags.
func systemMessage(c string) string {
	body := c
	if i := strings.LastIndex(body, "</SYSTEM_MESSAGE>"); i >= 0 {
		body = body[:i]
		if j := strings.LastIndex(body, "<SYSTEM_MESSAGE>"); j >= 0 {
			body = body[j+len("<SYSTEM_MESSAGE>"):]
		}
	}
	body = strings.TrimSpace(body)
	if strings.HasPrefix(body, "[Message]") {
		if _, rest, ok := strings.Cut(body, " content="); ok {
			body = rest
		}
	}
	return strings.TrimSpace(body)
}

// history turns transcript steps into PeerChirp history items.
func history(steps []step) []protocol.HistoryItem {
	var items []protocol.HistoryItem
	for _, s := range steps {
		if role, text, ok := s.text(); ok {
			items = append(items, protocol.HistoryItem{Role: role, Text: text, At: s.at()})
		}
	}
	return items
}

// containsMarker reports whether the transcript holds marker anywhere.
func containsMarker(id, marker string) (bool, error) {
	p, err := transcriptPath(id)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return false, err
	}
	return bytes.Contains(b, []byte(marker)), nil
}

// turnAfter reports, for the turn a message started, whether the
// transcript holds the message and the model's last answer after it.
func turnAfter(steps []step, marker string) (found bool, final string) {
	for _, s := range steps {
		if !found {
			found = strings.Contains(s.Content, marker)
			continue
		}
		if s.Type == "PLANNER_RESPONSE" && strings.TrimSpace(s.Content) != "" {
			final = strings.TrimSpace(s.Content)
		}
	}
	return found, final
}
