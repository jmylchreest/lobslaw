package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

type reconnectRunner struct {
	calls                       atomic.Int32
	started, release, cancelled chan struct{}
}

func (r *reconnectRunner) Run(ctx context.Context, request turn.Request) (*turn.Response, error) {
	r.calls.Add(1)
	select {
	case r.started <- struct{}{}:
	default:
	}
	select {
	case <-ctx.Done():
		close(r.cancelled)
		return nil, ctx.Err()
	case <-r.release:
		return &turn.Response{Reply: "Hello after reconnect", ContextUsage: &turn.ContextUsage{PromptTokens: 123, WindowTokens: 4096, Approximate: true, ToolOutputWithheld: true}, Messages: []turn.Message{{Role: "user", Content: request.Message}, {Role: "assistant", Content: "Hello after reconnect"}}}, nil
	}
}
func (r *reconnectRunner) Resume(ctx context.Context, request turn.Request, _ []turn.Message) (*turn.Response, error) {
	return r.Run(ctx, request)
}

func readChatTurn(t *testing.T, response *http.Response) chatTurn {
	t.Helper()
	defer func() { _ = response.Body.Close() }()
	var result chatTurn
	if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
		t.Fatal(err)
	}
	return result
}
func awaitChatTurn(t *testing.T, server *Server, id, state string, auth http.Header) chatTurn {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		response := doJSON(t, http.MethodGet, webBaseURL(server)+"/v1/chat-turns/"+id, "", auth)
		if response.StatusCode != 200 {
			t.Fatal(response.StatusCode)
		}
		result := readChatTurn(t, response)
		if result.State == state {
			return result
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("turn did not reach %s", state)
	return chatTurn{}
}

func TestRetainedChatDisconnectIdempotencyOwnershipAndCancellation(t *testing.T) {
	for _, remote := range []bool{false, true} {
		t.Run(map[bool]string{false: "local", true: "remote"}[remote], func(t *testing.T) {
			runner := &reconnectRunner{started: make(chan struct{}, 1), release: make(chan struct{}), cancelled: make(chan struct{})}
			backend := startWebREST(t, runner, func(c *RESTConfig) {
				c.Bots = stubBots{rec: &pb.BotRecord{Id: "chief", Owner: "user:alice", Enabled: true}}
			})
			server := backend
			if remote {
				client := testConsoleClient(t, backend)
				server = startWebREST(t, nil, func(c *RESTConfig) { c.RemoteConsole = client })
			}
			auth := http.Header{"Authorization": {"Bearer " + mintJWTWith(t, "alice@idp", nil)}}
			body := `{"id":"reconnect-test","bot":"chief","message":"hello"}`
			response := doJSON(t, http.MethodPost, webBaseURL(server)+"/v1/chat-turns", body, auth)
			if response.StatusCode != 202 {
				t.Fatal(response.StatusCode)
			}
			_ = response.Body.Close() // The entire HTTP request is gone while execution continues.
			select {
			case <-runner.started:
			case <-time.After(time.Second):
				t.Fatal("not started")
			}
			retry := doJSON(t, http.MethodPost, webBaseURL(server)+"/v1/chat-turns", body, auth)
			if retry.StatusCode != 202 {
				t.Fatal(retry.StatusCode)
			}
			_ = retry.Body.Close()
			if runner.calls.Load() != 1 {
				t.Fatal("duplicate execution")
			}
			foreign := http.Header{"Authorization": {"Bearer " + mintJWTWith(t, "bob", nil)}}
			for _, method := range []string{http.MethodGet, http.MethodDelete} {
				result := doJSON(t, method, webBaseURL(server)+"/v1/chat-turns/reconnect-test", "", foreign)
				if result.StatusCode != 404 {
					t.Fatalf("foreign %s returned %d", method, result.StatusCode)
				}
				_ = result.Body.Close()
			}
			close(runner.release)
			result := awaitChatTurn(t, server, "reconnect-test", "completed", auth)
			if !strings.Contains(string(result.Data), "Hello after reconnect") {
				t.Fatal(string(result.Data))
			}
			assertRetainedContextUsage(t, result.Data, &pb.ConsoleBotReply{})
			discovery := doJSON(t, http.MethodGet, webBaseURL(server)+"/v1/chat-turns?bot=chief", "", auth)
			defer func() { _ = discovery.Body.Close() }()
			var latest chatDiscovery
			if err := json.NewDecoder(discovery.Body).Decode(&latest); err != nil {
				t.Fatal(err)
			}
			if discovery.StatusCode != http.StatusOK || latest.Turn == nil || latest.Turn.ID != result.ID ||
				latest.ReplyID != result.ID || latest.ReplyDurableID == "" || latest.Turn.Order != result.Order ||
				!strings.Contains(string(latest.ReplyUsage), `"promptTokens":"123"`) {
				t.Fatalf("unexpected discovery: %+v", latest)
			}

			if runner.calls.Load() != 1 {
				t.Fatal("reconnect ran again")
			}
		})
	}
}

func assertRetainedContextUsage(t *testing.T, data []byte, reply interface {
	proto.Message
	GetContextUsage() *pb.ConsoleContextUsage
}) {
	t.Helper()
	if err := protojson.Unmarshal(data, reply); err != nil {
		t.Fatal(err)
	}
	usage := reply.GetContextUsage()
	if usage.GetPromptTokens() != 123 || usage.GetWindowTokens() != 4096 || !usage.GetApproximate() || !usage.GetToolOutputWithheld() {
		t.Fatalf("retained context usage = %v", usage)
	}
}

// The meter is dropped, never the reply, when only the meter breaks a journal limit.
// Each case finds the largest reply that fits without the meter, then sends it with one.
func TestChatJournalDropsContextUsageBeforeTheReply(t *testing.T) {
	for name, tc := range map[string]struct{ message, text string }{
		// HTML-sensitive text grows sixfold in the encrypted record, which hits the outer limit first.
		"record": {strings.Repeat("<", 90_000), "a"},
		// A few HTML-sensitive characters leave the record small, so the reply payload limit applies.
		"payload": {"hello", "<&>"},
	} {
		t.Run(name, func(t *testing.T) {
			journal := newChatTurns()
			if err := journal.open(t.Context(), filepath.Join(t.TempDir(), "auth", "browser-sessions.json")); err != nil {
				t.Fatal(err)
			}
			payload := func(size int, usage bool) []byte {
				reply := &pb.ConsoleReply{Reply: strings.Repeat(tc.text, 1000) + strings.Repeat("a", size)}
				if usage {
					reply.ContextUsage = &pb.ConsoleContextUsage{PromptTokens: 123, WindowTokens: 4096}
				}
				raw, err := protojson.Marshal(reply)
				if err != nil {
					t.Fatal(err)
				}
				return raw
			}
			if _, _, err := journal.create("alice", chatTurnRequest{ID: "edge", Bot: "b", Message: tc.message}, func() {}); err != nil {
				t.Fatal(err)
			}
			journal.wg.Done()
			// event stamps its own completion time, and RFC 3339 drops trailing zeros.
			// Size with the longest timestamp and test the meter with the shortest, so
			// whatever time event writes, only the meter crosses the limit.
			longest := time.Date(2026, 12, 17, 23, 0, 0, 123456789, time.UTC)
			shortest := time.Date(2026, 12, 17, 23, 0, 0, 0, time.UTC)
			fitsAt := func(updated time.Time, size int, usage bool) (bool, bool) {
				turn := journal.get("alice", "edge")
				turn.State, turn.Event, turn.Data, turn.UpdatedAt = "completed", "final", payload(size, usage), updated
				_, err := journal.encode(turn)
				return err == nil, errors.Is(err, errChatReplyTooLarge)
			}
			low, high := 0, chatTurnMaxBytes
			for low < high {
				if mid := (low + high + 1) / 2; first(fitsAt(longest, mid, false)) {
					low = mid
				} else {
					high = mid - 1
				}
			}
			ok, payloadLimit := fitsAt(shortest, low, true)
			if low == 0 || ok || payloadLimit != (name == "payload") {
				t.Fatalf("size %d does not reach the %s limit only with the meter", low, name)
			}
			if err := journal.event("alice", "edge", "final", payload(low, true)); err != nil {
				t.Fatalf("the reply was lost to its optional meter: %v", err)
			}
			got := journal.get("alice", "edge")
			if got.State != "completed" || strings.Contains(string(got.Data), "contextUsage") || !strings.Contains(string(got.Data), tc.text) {
				t.Fatalf("want the reply kept without its meter, got state %q", got.State)
			}
		})
	}
}

func first(a, _ bool) bool { return a }

func TestChatDiscoveryOrdersAttemptsAndVisibleReplies(t *testing.T) {
	journal := newChatTurns()
	reply, err := protojson.Marshal(&pb.ConsoleBotReply{Text: "done", ContextUsage: &pb.ConsoleContextUsage{PromptTokens: 9, WindowTokens: 64}})
	if err != nil {
		t.Fatal(err)
	}
	add := func(id, event string, data []byte) {
		t.Helper()
		if _, _, err := journal.create("alice", chatTurnRequest{ID: id, Bot: "b", Message: id}, func() {}); err != nil {
			t.Fatal(err)
		}
		journal.wg.Done()
		if event == "" {
			journal.stop("alice", id)
		} else if err := journal.event("alice", id, event, data); err != nil {
			t.Fatal(err)
		}
	}
	add("answered", "reply", reply)
	add("stopped", "", nil)
	answered := journal.entries[chatTurnKey("alice", "answered")]
	stopped := journal.entries[chatTurnKey("alice", "stopped")]
	stopped.CreatedAt = answered.CreatedAt // Exact tie.
	got := journal.discover("alice", "b", "")
	if got.Turn.ID != "stopped" || got.ReplyID != "answered" || !strings.Contains(string(got.ReplyUsage), `"promptTokens":"9"`) {
		t.Fatalf("unexpected stopped discovery: %+v", got)
	}
	add("no-meter", "reply", []byte(`{"text":"new","turnId":"stored-new"}`))
	newer := journal.entries[chatTurnKey("alice", "no-meter")]
	newer.CreatedAt = stopped.CreatedAt.Add(-time.Minute) // Wall clock moved back.
	add("empty", "reply", []byte(`{"contextUsage":{"promptTokens":"99"}}`))
	got = journal.discover("alice", "b", "")
	if got.Turn.ID != "empty" || got.ReplyID != "no-meter" || got.ReplyDurableID != "stored-new" || got.ReplyUsage != nil {
		t.Fatalf("unexpected meterless discovery: %+v", got)
	}
	if got := journal.discover("bob", "b", ""); got.Turn != nil || got.ReplyID != "" {
		t.Fatalf("another owner saw %+v", got)
	}
}

func TestRetainedChatExplicitStop(t *testing.T) {
	runner := &reconnectRunner{started: make(chan struct{}, 1), release: make(chan struct{}), cancelled: make(chan struct{})}
	server := startWebREST(t, runner, func(c *RESTConfig) {
		c.Bots = stubBots{rec: &pb.BotRecord{Id: "chief", Owner: "user:alice", Enabled: true}}
	})
	auth := http.Header{"Authorization": {"Bearer " + mintJWTWith(t, "alice@idp", nil)}}
	response := doJSON(t, http.MethodPost, webBaseURL(server)+"/v1/chat-turns", `{"id":"stop-test","bot":"chief","message":"hello"}`, auth)
	_ = response.Body.Close()
	<-runner.started
	response = doJSON(t, http.MethodDelete, webBaseURL(server)+"/v1/chat-turns/stop-test", "", auth)
	if readChatTurn(t, response).State != "cancelled" {
		t.Fatal("stop did not retain cancellation")
	}
	select {
	case <-runner.cancelled:
	case <-time.After(time.Second):
		t.Fatal("runner not cancelled")
	}
}

func TestRetainedChatPendingConfirmationSurvivesReconnect(t *testing.T) {
	runner := &approvalConsoleRunner{resumed: make(chan turn.Request, 1)}
	server := startWebREST(t, runner, func(c *RESTConfig) {
		c.Bots = stubBots{rec: &pb.BotRecord{Id: "chief", Owner: "user:alice", Enabled: true}}
	})
	auth := http.Header{"Authorization": {"Bearer " + mintJWTWith(t, "alice@idp", nil)}}
	response := doJSON(t, http.MethodPost, webBaseURL(server)+"/v1/chat-turns", `{"id":"approval","bot":"chief","message":"write"}`, auth)
	_ = response.Body.Close()
	waiting := awaitChatTurn(t, server, "approval", "waiting", auth)
	var prompt struct {
		ID string `json:"promptId"`
	}
	if err := json.Unmarshal(waiting.Data, &prompt); err != nil || prompt.ID == "" {
		t.Fatal("missing pending confirmation")
	}
	// A heartbeat cannot replace the prompt needed by the reopened browser.
	for _, progress := range []string{"working", "typing", "interim", "queued"} {
		if err := server.chatTurns.event("alice", "approval", progress, json.RawMessage(`{"text":"still working"}`)); err != nil {
			t.Fatal(err)
		}
		if got := server.chatTurns.get("alice", "approval"); got.Event != "needs_confirmation" {
			t.Fatalf("%s erased the pending question", progress)
		}
	}
	response = doJSON(t, http.MethodPost, webBaseURL(server)+"/v1/prompts/"+prompt.ID+"/resolve", `{"approve":true}`, auth)
	if response.StatusCode != 200 {
		t.Fatal(response.StatusCode)
	}
	_ = response.Body.Close()
	awaitChatTurn(t, server, "approval", "completed", auth)
}

func TestRetainedChatLogoutStopsServerOwnedExecution(t *testing.T) {
	runner := &reconnectRunner{started: make(chan struct{}, 1), release: make(chan struct{}), cancelled: make(chan struct{})}
	server := startWebREST(t, runner, func(c *RESTConfig) {
		c.Bots = stubBots{rec: &pb.BotRecord{Id: "chief", Owner: "user:alice", Enabled: true}}
	})
	if err := server.logins.put(&loginSession{ID: "browser", UserID: "alice", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	auth := http.Header{"Cookie": {LoginCookieName + "=browser"}, "Origin": {webBaseURL(server)}}
	response := doJSON(t, http.MethodPost, webBaseURL(server)+"/v1/chat-turns", `{"id":"logout","bot":"chief","message":"hello"}`, auth)
	if response.StatusCode != 202 {
		t.Fatal(response.StatusCode)
	}
	_ = response.Body.Close()
	<-runner.started
	response = doJSON(t, http.MethodDelete, webBaseURL(server)+"/v1/session", "", auth)
	_ = response.Body.Close()
	select {
	case <-runner.cancelled:
	case <-time.After(time.Second):
		t.Fatal("logout left execution running")
	}
}

func TestChatJournalEncryptsResultsAndMarksInterruptedWork(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth", "browser-sessions.json")
	journal := newChatTurns()
	if err := journal.open(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"done", "running"} {
		_, created, err := journal.create("alice", chatTurnRequest{ID: id, Bot: id, Message: "private greeting"}, func() {})
		if err != nil || !created {
			t.Fatal(err)
		}
		journal.wg.Done()
	}
	result, err := protojson.Marshal(protoMessageResponse(messageResponse{
		Reply: "private result", ContextUsage: &turn.ContextUsage{PromptTokens: 123, WindowTokens: 4096, Approximate: true, ToolOutputWithheld: true},
	}))
	if err != nil {
		t.Fatal(err)
	}
	if err := journal.event("alice", "done", "final", result); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(journal.dir, chatTurnKey("alice", "done")+".turn")
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "private") {
		t.Fatal("plaintext transcript on disk")
	}
	info, _ := os.Stat(file)
	if info.Mode().Perm() != 0o600 {
		t.Fatal("journal file not private")
	}
	reopened := newChatTurns()
	if err := reopened.open(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	got := reopened.get("alice", "done")
	if got == nil || got.State != "completed" || !strings.Contains(string(got.Data), "private result") {
		t.Fatal("completed result lost")
	}
	assertRetainedContextUsage(t, got.Data, &pb.ConsoleReply{})
	if got := reopened.get("alice", "running"); got == nil || got.State != "interrupted" {
		t.Fatal("unfinished turn was replayable")
	}
	if reopened.get("bob", "done") != nil {
		t.Fatal("foreign result leaked")
	}
}

func TestChatJournalCreationFailureDoesNotAdmitWork(t *testing.T) {
	journal := newChatTurns()
	path := filepath.Join(t.TempDir(), "sessions.json")
	if err := journal.open(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(journal.dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(journal.dir, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, created, err := journal.create("alice", chatTurnRequest{ID: "fail", Message: "test"}, func() {})
	if err == nil || created || len(journal.entries) != 0 {
		t.Fatal("failed persistence admitted work")
	}
}

// queueRunner reports a queue position, then the start, through the turn's context.
type queueRunner struct{ queued, start, release chan struct{} }

func (r *queueRunner) Run(ctx context.Context, request turn.Request) (*turn.Response, error) {
	notice := turn.QueueNoticeFrom(ctx)
	if notice != nil {
		notice(2)
	}
	close(r.queued)
	<-r.start
	if notice != nil {
		notice(-1)
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-r.release:
		return &turn.Response{Reply: "done", Messages: []turn.Message{{Role: "user", Content: request.Message}, {Role: "assistant", Content: "done"}}}, nil
	}
}

func (r *queueRunner) Resume(ctx context.Context, request turn.Request, _ []turn.Message) (*turn.Response, error) {
	return r.Run(ctx, request)
}

// awaitTurnEvent polls the journal until the turn's latest event is want.
func awaitTurnEvent(t *testing.T, server *Server, id, want string) *chatTurn {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if got := server.chatTurns.get("alice", id); got != nil && got.Event == want {
			return got
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("turn %s never reached %q: %+v", id, want, server.chatTurns.get("alice", id))
	return nil
}

func TestRetainedBotChatShowsQueuePosition(t *testing.T) {
	t.Parallel()
	for _, remote := range []bool{false, true} {
		name := "local"
		if remote {
			name = "forwarded"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			runner := &queueRunner{queued: make(chan struct{}), start: make(chan struct{}), release: make(chan struct{})}
			backend := startWebREST(t, runner, func(c *RESTConfig) {
				c.Bots = stubBots{rec: &pb.BotRecord{Id: "chief", Owner: "user:alice", Enabled: true}}
			})
			front := backend
			if remote {
				client := testConsoleClient(t, backend)
				front = startWebREST(t, nil, func(c *RESTConfig) { c.RemoteConsole = client })
			}
			auth := http.Header{"Authorization": {"Bearer " + mintJWTWith(t, "alice@idp", nil)}}
			response := doJSON(t, http.MethodPost, webBaseURL(front)+"/v1/chat-turns", `{"id":"line","bot":"chief","message":"hello"}`, auth)
			_ = response.Body.Close()
			<-runner.queued
			got := awaitTurnEvent(t, front, "line", "queued")
			var progress struct {
				Ahead int `json:"ahead"`
			}
			if json.Unmarshal(got.Data, &progress) != nil || progress.Ahead != 2 {
				t.Fatalf("queued data = %s, want 2 ahead", got.Data)
			}
			if err := front.chatTurns.event("alice", "line", "working", json.RawMessage(`{}`)); err != nil {
				t.Fatal(err)
			}
			if got := front.chatTurns.get("alice", "line"); got.Event != "queued" {
				t.Fatalf("a heartbeat replaced the queue position: %s", got.Event)
			}
			close(runner.start)
			awaitTurnEvent(t, front, "line", "started")
			close(runner.release)
			awaitChatTurn(t, front, "line", "completed", auth)
		})
	}
}
