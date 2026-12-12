package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Rasheek16/peerchirp/internal/adapter"
	"github.com/Rasheek16/peerchirp/internal/protocol"
	"github.com/Rasheek16/peerchirp/internal/sysx"
)

// documentsDir is the person's Documents folder; tests point it elsewhere.
var documentsDir = sysx.Documents

// chatsFolder matches the folders the Codex desktop app keeps its chats that
// belong to no project in, and lists under Chats: Documents/Codex/<date>/<name>
// (or <date>-<name>). It is the app's own rule.
var chatsFolder = regexp.MustCompile(`(?:^|[\\/])Documents[\\/]+Codex[\\/]+(?:\d{4}-\d{2}-\d{2}-[a-z0-9][a-z0-9-]*|\d{4}-\d{2}-\d{2}[\\/]+[a-z0-9][a-z0-9-]*)[\\/]*$`)

// ProjectlessFolder implements adapter.Projectless. It makes a new folder
// where the Codex desktop app keeps chats that belong to no project,
// Documents/Codex/<date>/<name from the title>, so the app lists the new
// thread under Chats; the Codex CLI opens it with codex resume.
func (a *Adapter) ProjectlessFolder(title string) (string, error) {
	day := filepath.Join(documentsDir(), "Codex", time.Now().Format("2006-01-02"))
	if err := os.MkdirAll(day, 0o755); err != nil {
		return "", err
	}
	base := folderName(title)
	for i := 1; i <= 100; i++ {
		name := base
		if i > 1 {
			name = fmt.Sprintf("%s-%d", base, i)
		}
		dir := filepath.Join(day, name)
		err := os.Mkdir(dir, 0o755)
		if err == nil {
			return dir, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return "", err
		}
	}
	return "", fmt.Errorf("no free folder name under %s", day)
}

// folderName makes a folder name the Codex app accepts for a chat: lower-case
// letters and digits joined by hyphens, from the title's first words.
func folderName(title string) string {
	var b strings.Builder
	gap := false
	for _, r := range strings.ToLower(title) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			if gap && b.Len() > 0 {
				if b.Len() >= 40 {
					break
				}
				b.WriteByte('-')
			}
			gap = false
			b.WriteRune(r)
			continue
		}
		gap = true
	}
	if b.Len() == 0 {
		return "peerchirp"
	}
	return b.String()
}

// OpenHints implements adapter.Opener. The app's codex://threads link opens
// the thread whether or not the app lists it.
func (a *Adapter) OpenHints(si protocol.SessionInfo) []protocol.OpenHint {
	app := protocol.OpenHint{Where: "Codex desktop app", How: "open the link", Link: "codex://threads/" + si.NativeID}
	switch {
	case chatsFolder.MatchString(si.Cwd):
		app.How = "under Chats, or open the link"
	case si.Cwd != "":
		app.How = "under the project for " + si.Cwd + " if that folder is one of your projects, or open the link"
	}
	return []protocol.OpenHint{{Where: "terminal", How: "codex resume " + si.NativeID}, app}
}

// LastTurn implements adapter.TurnReporter from the thread's newest turn.
func (a *Adapter) LastTurn(ctx context.Context, nativeID string) (adapter.TurnReport, error) {
	if err := protocol.ValidateNativeID(nativeID); err != nil {
		return adapter.TurnReport{}, err
	}
	c, err := a.control(ctx)
	if err != nil {
		return adapter.TurnReport{}, err
	}
	var turns []codexTurn
	raw, err := c.call(ctx, "thread/turns/list", map[string]any{"threadId": nativeID, "limit": 1, "sortDirection": "desc"})
	if err == nil {
		var resp struct {
			Data []codexTurn `json:"data"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			return adapter.TurnReport{}, err
		}
		turns = resp.Data
	} else {
		var re *rpcError
		if !errors.As(err, &re) {
			return adapter.TurnReport{}, err
		}
		// Older Codex has no thread/turns/list: read the whole thread.
		t, rerr := a.read(ctx, nativeID, true)
		if rerr != nil {
			return adapter.TurnReport{}, rerr
		}
		if err := json.Unmarshal(t.Turns, &turns); err != nil {
			return adapter.TurnReport{}, err
		}
		if len(turns) > 0 {
			turns = turns[len(turns)-1:]
		}
	}
	if len(turns) == 0 {
		return adapter.TurnReport{}, adapter.ErrNotFound
	}
	return turns[0].report(), nil
}

// codexTurn is the part of an app-server Turn that LastTurn reads.
type codexTurn struct {
	ID        string `json:"id"`
	Status    string `json:"status"`
	StartedAt *int64 `json:"startedAt"`
	Error     *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func (t codexTurn) report() adapter.TurnReport {
	r := adapter.TurnReport{ID: t.ID}
	switch t.Status {
	case "completed":
		r.Status = adapter.TurnCompleted
	case "failed":
		r.Status = adapter.TurnFailed
	case "interrupted":
		r.Status = adapter.TurnInterrupted
	case "inProgress":
		r.Status = adapter.TurnInProgress
	default:
		r.Status = t.Status
	}
	if t.StartedAt != nil {
		r.StartedAt = time.Unix(*t.StartedAt, 0)
	}
	if t.Error != nil {
		r.Error = t.Error.Message
	}
	return r
}
