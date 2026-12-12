package antigravity

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Rasheek16/peerchirp/internal/adapter"
	"github.com/Rasheek16/peerchirp/internal/config"
	"github.com/Rasheek16/peerchirp/internal/protocol"
)

func configProvider() config.Provider { return config.Provider{} }

const (
	idA = "406b3250-e98a-4640-bc7c-dd101aeccc0d"
	idB = "873bdb0b-747d-41bb-a40d-5677997cc3a6"
)

// fakeServer serves ConversationService the way the Antigravity app does,
// and writes the hub file that points at it.
func fakeServer(t *testing.T, states map[string]string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("PEERCHIRP_ANTIGRAVITY_HOME", home)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-antigravity-csrf-token") != "tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		conv := func(id string) map[string]any {
			return map[string]any{"id": id, "annotations": map[string]any{"title": "t-" + id[:4]},
				"metadata": map[string]any{"createTime": "2026-12-10T13:31:45.4Z", "projectId": "outside-of-project"},
				"state":    map[string]any{"runState": states[id], "summary": "summary " + id[:4], "updateTime": "2026-12-10T13:32:11Z"}}
		}
		switch strings.TrimPrefix(r.URL.Path, "/product.v1.ConversationService/") {
		case "GetConversation":
			id, _ := in["conversationId"].(string)
			if _, ok := states[id]; !ok {
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprintf(w, `{"code":"not_found","message":"conversation %s not found"}`, id)
				return
			}
			_ = json.NewEncoder(w).Encode(conv(id))
		case "ListConversations":
			_ = json.NewEncoder(w).Encode(map[string]any{"conversations": []any{conv(idB), conv(idA)}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	writeHub(t, home, u.Port(), os.Getpid())
}

func writeHub(t *testing.T, home, port string, pid int) {
	t.Helper()
	dir := filepath.Join(home, "daemon")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	b := fmt.Sprintf(`{"csrfToken":"tok","httpPort":%s,"httpsPort":1,"lsVersion":"2.39.0","pid":%d}`, port, pid)
	if err := os.WriteFile(filepath.Join(dir, "hub_"+port+".json"), []byte(b), 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeTranscript(t *testing.T, id string, lines ...string) {
	t.Helper()
	writeTranscriptIn(t, Home(), id, lines...)
}

func writeTranscriptIn(t *testing.T, home, id string, lines ...string) {
	t.Helper()
	dir := filepath.Join(home, "brain", id, ".system_generated", "logs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "transcript_full.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLiveStateFollowsTheApp(t *testing.T) {
	fakeServer(t, map[string]string{idA: "RUN_STATE_IDLE", idB: "RUN_STATE_RUNNING"})
	a := New()
	ctx := context.Background()
	for id, want := range map[string]protocol.SessionState{idA: protocol.SessionIdle, idB: protocol.SessionRunning} {
		st, _, pid, err := a.LiveState(ctx, id)
		if err != nil || st != want || pid != os.Getpid() {
			t.Fatalf("%s: got %s pid %d err %v, want %s with the server's pid", id, st, pid, err, want)
		}
	}
	if st, _, _, _ := a.LiveState(ctx, "00000000-0000-4000-8000-000000000000"); st != protocol.SessionDeleted {
		t.Fatalf("missing conversation: got %s", st)
	}
	if ok, _ := a.Available(ctx, idA); !ok {
		t.Fatal("not available with the app running")
	}
	list, err := a.ListSessions(ctx, adapter.ListFilter{})
	if err != nil || len(list) != 2 || list[0].NativeID != idB || list[0].Title != "t-873b" || list[0].State != protocol.SessionRunning {
		t.Fatalf("list: %+v %v", list, err)
	}
}

func TestClosedAppMeansDormantAndWaiting(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PEERCHIRP_ANTIGRAVITY_HOME", home)
	// A hub file left behind by an app that exited.
	writeHub(t, home, "58654", 0x7ffffff0)
	writeTranscript(t, idA, `{"step_index":0,"type":"USER_INPUT","created_at":"2026-12-10T13:31:45Z","content":"<USER_REQUEST>\nfix the build\n</USER_REQUEST>\n<ADDITIONAL_METADATA>x</ADDITIONAL_METADATA>"}`)
	a := New()
	ctx := context.Background()
	if ok, why := a.Available(ctx, idA); ok || !strings.Contains(why, "not running") {
		t.Fatalf("available with the app closed: %v %q", ok, why)
	}
	if st, _, pid, _ := a.LiveState(ctx, idA); st != protocol.SessionDormant || pid != 0 {
		t.Fatalf("got %s pid %d", st, pid)
	}
	if st, _, _, _ := a.LiveState(ctx, idB); st != protocol.SessionDeleted {
		t.Fatalf("a conversation with no transcript: got %s", st)
	}
	list, _ := a.ListSessions(ctx, adapter.ListFilter{})
	if len(list) != 1 || list[0].NativeID != idA || list[0].Preview != "fix the build" {
		t.Fatalf("offline list: %+v", list)
	}
	if res := a.RunTurn(ctx, adapter.TurnRequest{NativeID: idA, Prompt: "x"}, adapter.TurnObserver{}); res.Err == nil || res.Delivered {
		t.Fatalf("a turn ran with the app closed: %+v", res)
	}
}

func TestHistoryAndMarkers(t *testing.T) {
	t.Setenv("PEERCHIRP_ANTIGRAVITY_HOME", t.TempDir())
	writeTranscript(t, idA,
		`{"step_index":0,"type":"USER_INPUT","created_at":"2026-12-10T13:31:45Z","content":"<USER_REQUEST>\nhello\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\ntime\n</ADDITIONAL_METADATA>"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-12-10T13:31:46Z","tool_calls":[{"name":"run_command"}]}`,
		`{"step_index":2,"type":"GENERIC","created_at":"2026-12-10T13:31:47Z","content":"Command output: ok"}`,
		`{"step_index":3,"type":"PLANNER_RESPONSE","created_at":"2026-12-10T13:31:48Z","content":"Hi there."}`,
		`{"step_index":4,"type":"SYSTEM_MESSAGE","created_at":"2026-12-10T13:35:12Z","content":"The following is a <SYSTEM_MESSAGE> not actually sent by the user.\n\n<SYSTEM_MESSAGE>\n[Message] timestamp=2026-12-10T13:35:12Z sender=system priority=MESSAGE_PRIORITY_HIGH content=<peerchirp-message id=\"msg_ab12\" from=\"claude:x\">what is 6x7?</peerchirp-message>\n</SYSTEM_MESSAGE>"}`,
		`{"step_index":5,"type":"PLANNER_RESPONSE","created_at":"2026-12-10T13:35:13Z","content":"42"}`,
		`{"step_index":6,"type":"PLANNER_RESPONSE","created_at":"2026-12-10T13:35:14Z","content":"`)
	a := New()
	h, err := a.History(context.Background(), idA, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, it := range h.Items {
		got = append(got, it.Role+":"+it.Text)
	}
	want := []string{"user:hello", "assistant:Hi there.", `system:<peerchirp-message id="msg_ab12" from="claude:x">what is 6x7?</peerchirp-message>`, "assistant:42"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("history:\n got %q\nwant %q", got, want)
	}
	if ok, _ := a.Contains(context.Background(), idA, "msg_ab12"); !ok {
		t.Fatal("marker not found")
	}
	steps, _ := readSteps(idA, 0)
	if found, final := turnAfter(steps, "msg_ab12"); !found || final != "42" {
		t.Fatalf("turnAfter: %v %q", found, final)
	}
	if _, err := a.History(context.Background(), "../../etc", "", 10); err == nil {
		t.Fatal("a path outside the transcripts was read")
	}
}

func TestValidateNew(t *testing.T) {
	a := New()
	ok := []*protocol.NewSessionSpec{nil, {}, {Model: "flash"}, {Model: "pro", Title: "x"}, {Model: "gemini-4-hydrogen-tiered-high"}}
	for _, s := range ok {
		if err := a.ValidateNew(context.Background(), s, configProvider()); err != nil {
			t.Fatalf("%+v: %v", s, err)
		}
	}
	s := &protocol.NewSessionSpec{Workspace: "D:/work"}
	if err := a.ValidateNew(context.Background(), s, configProvider()); err != nil || s.Workspace != "" {
		t.Fatalf("a new conversation keeps the folder %q (%v); Antigravity starts it with none", s.Workspace, err)
	}
	bad := []*protocol.NewSessionSpec{{Mode: "yolo"}, {Effort: "high"}, {Options: map[string]string{"x": "y"}}, {Model: "bad model"}}
	for _, s := range bad {
		if err := a.ValidateNew(context.Background(), s, configProvider()); err == nil {
			t.Fatalf("%+v accepted", s)
		}
	}
}
