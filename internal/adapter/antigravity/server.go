package antigravity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/Rasheek16/peerchirp/internal/adapter"
	"github.com/Rasheek16/peerchirp/internal/sysx"
)

// Home is Antigravity's data directory (~/.gemini/antigravity). PeerChirp's
// tests point PEERCHIRP_ANTIGRAVITY_HOME elsewhere.
func Home() string {
	if h := os.Getenv("PEERCHIRP_ANTIGRAVITY_HOME"); h != "" {
		return h
	}
	return sysx.HomeFile(".gemini", "antigravity")
}

// ConfigDir is Antigravity's global customization root (~/.gemini/config),
// where it discovers plugins and keeps its settings.
func ConfigDir() string {
	if h := os.Getenv("PEERCHIRP_ANTIGRAVITY_CONFIG"); h != "" {
		return h
	}
	return sysx.HomeFile(".gemini", "config")
}

// server is the running Antigravity language server, as it describes itself
// in daemon/hub_<port>.json. The CSRF token authenticates local callers;
// PeerChirp never writes it anywhere.
type server struct {
	PID      int    `json:"pid"`
	HTTPPort int    `json:"httpPort"`
	CSRF     string `json:"csrfToken"`
	Version  string `json:"lsVersion"`
}

// errNotRunning means no live Antigravity language server was found.
var errNotRunning = errors.New("Antigravity is not running")

// findServer returns the live language server, preferring the most recently
// written description when several are left behind.
func findServer() (server, error) {
	files, _ := filepath.Glob(filepath.Join(Home(), "daemon", "hub_*.json"))
	sort.Slice(files, func(i, j int) bool { return modTime(files[i]).After(modTime(files[j])) })
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var s server
		if json.Unmarshal(b, &s) != nil || s.HTTPPort <= 0 || s.HTTPPort > 65535 || s.CSRF == "" || s.PID <= 0 {
			continue
		}
		if sysx.Alive(s.PID) {
			return s, nil
		}
	}
	return server{}, errNotRunning
}

func modTime(path string) time.Time {
	st, err := os.Stat(path)
	if err != nil {
		return time.Time{}
	}
	return st.ModTime()
}

var httpClient = &http.Client{Timeout: 30 * time.Second}

// rpcError is a Connect error body.
type rpcError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// call runs one ConversationService method over Connect HTTP+JSON.
func (s server) call(ctx context.Context, method string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	url := fmt.Sprintf("http://127.0.0.1:%d/product.v1.ConversationService/%s", s.HTTPPort, method)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connect-Protocol-Version", "1")
	req.Header.Set("x-antigravity-csrf-token", s.CSRF)
	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("Antigravity's local server did not answer: %w", err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		var e rpcError
		_ = json.Unmarshal(b, &e)
		if e.Code == "not_found" {
			return adapter.ErrNotFound
		}
		msg := e.Message
		if msg == "" {
			msg = strings.TrimSpace(string(b))
		}
		return fmt.Errorf("Antigravity %s: HTTP %d %s: %s", method, resp.StatusCode, e.Code, clip(msg, 300))
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(b, out)
}

// conversation is ConversationService's Conversation.
type conversation struct {
	ID       string `json:"id"`
	Metadata struct {
		CreateTime           string `json:"createTime"`
		ProjectID            string `json:"projectId"`
		ParentConversationID string `json:"parentConversationId"`
		RootConversationID   string `json:"rootConversationId"`
	} `json:"metadata"`
	Annotations struct {
		Title    string `json:"title"`
		Archived bool   `json:"archived"`
	} `json:"annotations"`
	State struct {
		Summary    string `json:"summary"`
		RunState   string `json:"runState"`
		UpdateTime string `json:"updateTime"`
	} `json:"state"`
}

func (s server) get(ctx context.Context, id string) (conversation, error) {
	var r struct {
		Conversation *conversation `json:"conversation"`
	}
	// GetConversation returns the Conversation itself; tolerate a wrapped
	// one as CreateConversation returns it.
	var raw json.RawMessage
	if err := s.call(ctx, "GetConversation", map[string]string{"conversationId": id}, &raw); err != nil {
		return conversation{}, err
	}
	if json.Unmarshal(raw, &r) == nil && r.Conversation != nil && r.Conversation.ID != "" {
		return *r.Conversation, nil
	}
	var c conversation
	if err := json.Unmarshal(raw, &c); err != nil {
		return conversation{}, err
	}
	if c.ID == "" {
		return conversation{}, adapter.ErrNotFound
	}
	return c, nil
}

func (s server) list(ctx context.Context, limit int) ([]conversation, error) {
	var out []conversation
	token := ""
	for len(out) < limit {
		req := map[string]any{"pageSize": 100, "includeArchived": true}
		if token != "" {
			req["pageToken"] = token
		}
		var r struct {
			Conversations []conversation `json:"conversations"`
			NextPageToken string         `json:"nextPageToken"`
		}
		if err := s.call(ctx, "ListConversations", req, &r); err != nil {
			return out, err
		}
		out = append(out, r.Conversations...)
		if r.NextPageToken == "" || len(r.Conversations) == 0 {
			break
		}
		token = r.NextPageToken
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s server) create(ctx context.Context, prompt, title, model string) (conversation, error) {
	req := map[string]any{"prompt": []any{map[string]string{"text": prompt}}}
	if title != "" {
		req["title"] = title
	}
	if model != "" {
		req["model"] = model
	}
	var r struct {
		Conversation conversation `json:"conversation"`
	}
	if err := s.call(ctx, "CreateConversation", req, &r); err != nil {
		return conversation{}, err
	}
	if r.Conversation.ID == "" {
		return conversation{}, errors.New("Antigravity created no conversation")
	}
	return r.Conversation, nil
}

// maxSend keeps a message within the Windows command-line limit:
// `agentapi send-message` takes it as an argument.
const maxSend = 30000

// send hands a message to a conversation with the language server's own
// `agentapi send-message`: an idle conversation starts a turn with it, a
// running one takes it before its next model call. Antigravity shows it to
// the model as a system message.
func (s server) send(ctx context.Context, id, text string) (string, error) {
	if len(text) > maxSend {
		return "", fmt.Errorf("message too long for Antigravity (%d bytes; limit %d)", len(text), maxSend)
	}
	exe, err := agentAPI()
	if err != nil {
		return "", err
	}
	cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, exe, "agentapi", "send-message", id, text)
	// Only the server's address and token: a conversation id inherited from
	// an Antigravity terminal would make the message look sent by it.
	var env []string
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); !strings.HasPrefix(strings.ToUpper(k), "ANTIGRAVITY_") {
			env = append(env, kv)
		}
	}
	cmd.Env = append(env, fmt.Sprintf("ANTIGRAVITY_LS_ADDRESS=127.0.0.1:%d", s.HTTPPort), "ANTIGRAVITY_CSRF_TOKEN="+s.CSRF)
	sysx.Background(cmd)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	runErr := cmd.Run()
	var r struct {
		Response struct {
			SendMessage struct {
				RecipientID string `json:"recipientId"`
			} `json:"sendMessage"`
		} `json:"response"`
		Error string `json:"error"`
	}
	_ = json.Unmarshal(out.Bytes(), &r)
	switch {
	case r.Error != "":
		return "", fmt.Errorf("Antigravity refused the message: %s", clip(r.Error, 300))
	case runErr != nil:
		return "", fmt.Errorf("agentapi send-message failed (%v): %s", runErr, clip(strings.TrimSpace(out.String()), 300))
	case r.Response.SendMessage.RecipientID != id:
		return "", fmt.Errorf("agentapi send-message gave no confirmation: %s", clip(strings.TrimSpace(out.String()), 300))
	}
	return "Antigravity accepted the message for conversation " + id + " (agentapi send-message)", nil
}

var quotedExe = regexp.MustCompile(`"([^"]*language_server[^"]*)"`)

// agentAPI finds the language server program, whose `agentapi` subcommand
// messages conversations. Antigravity writes a shim, bin/agentapi(.bat),
// that names it.
func agentAPI() (string, error) {
	for _, name := range []string{"agentapi.bat", "agentapi.cmd", "agentapi"} {
		b, err := os.ReadFile(filepath.Join(Home(), "bin", name))
		if err != nil {
			continue
		}
		if m := quotedExe.FindSubmatch(b); m != nil && sysx.Runnable(string(m[1])) {
			return string(m[1]), nil
		}
	}
	if app, err := Executable(); err == nil {
		name := "language_server"
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		p := filepath.Join(filepath.Dir(app), "resources", "bin", name)
		if sysx.Runnable(p) {
			return p, nil
		}
	}
	return "", errors.New("cannot find Antigravity's agentapi program (bin/agentapi in " + Home() + ")")
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
