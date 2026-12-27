package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	jwtlib "github.com/golang-jwt/jwt/v5"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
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

// failingRunner fails the turn with a fixed error, the way a budget refusal or a
// provider failure surfaces through a real runner.
type failingRunner struct{ err error }

func (r *failingRunner) Run(context.Context, turn.Request) (*turn.Response, error) {
	return nil, r.err
}

func (r *failingRunner) Resume(context.Context, turn.Request, []turn.Message) (*turn.Response, error) {
	return nil, r.err
}

// A streamed error keeps the runner's own message; only a turn that ends without
// a result gets the fixed interruption text.
func TestRetainedBotChatKeepsStreamedError(t *testing.T) {
	t.Parallel()
	for _, remote := range []bool{false, true} {
		name := "local"
		if remote {
			name = "forwarded"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			runner := &failingRunner{err: errors.New("budget exhausted for this turn")}
			backend := startWebREST(t, runner, func(c *RESTConfig) {
				c.Bots = stubBots{rec: &pb.BotRecord{Id: "chief", Owner: "user:alice", Enabled: true}}
			})
			front := backend
			if remote {
				client := testConsoleClient(t, backend)
				front = startWebREST(t, nil, func(c *RESTConfig) { c.RemoteConsole = client })
			}
			auth := http.Header{"Authorization": {"Bearer " + mintJWTWith(t, "alice@idp", nil)}}
			response := doJSON(t, http.MethodPost, webBaseURL(front)+"/v1/chat-turns", `{"id":"failed-run","bot":"chief","message":"hello"}`, auth)
			_ = response.Body.Close()
			got := awaitChatTurn(t, front, "failed-run", "failed", auth)
			if !strings.Contains(string(got.Data), "budget exhausted for this turn") {
				t.Fatalf("runner's error message not retained: %s", got.Data)
			}
		})
	}
}

type checkpointChatRunner struct {
	before  func()
	content string
	turn.Runner
	uncertain bool
	ready     chan error
	release   chan struct{}
}

func (r *checkpointChatRunner) Run(ctx context.Context, request turn.Request) (*turn.Response, error) {
	if r.before != nil {
		r.before()
	}
	_, sink := turn.TakeCheckpointSink(ctx)
	if sink == nil {
		err := errors.New("private checkpoint sink missing")
		r.ready <- err
		return nil, err
	}
	checkpoint := turn.EncodeContinuation(&turn.Continuation{Request: request, Messages: []turn.Message{{Role: "tool", Content: "private execution evidence", ToolCallID: "completed"}}})
	if r.content != "" {
		checkpoint.Messages[0].Content = r.content
	}
	checkpoint.SpentUsd, checkpoint.ToolCalls = 0.125, 2
	err := sink(checkpoint)
	if err == nil && r.uncertain {
		err = sink(nil)
	}
	r.ready <- err
	if err != nil {
		return nil, err
	}
	select {
	case <-r.release:
		return &turn.Response{Reply: "done"}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// blockingResumeRunner records what a resumed run is given, then holds the run
// open until the test releases it, so the claimed state stays observable.
type blockingResumeRunner struct {
	runs, resumes    int
	request          turn.Request
	prior            []turn.Message
	entered, release chan struct{}
}

func (r *blockingResumeRunner) Run(_ context.Context, request turn.Request) (*turn.Response, error) {
	r.runs++
	r.request = request
	return &turn.Response{Reply: "fresh reply"}, nil
}

func (r *blockingResumeRunner) Resume(_ context.Context, request turn.Request, prior []turn.Message) (*turn.Response, error) {
	r.resumes++
	r.request, r.prior = request, prior
	close(r.entered)
	<-r.release
	return &turn.Response{Reply: "resumed reply"}, nil
}

func TestRetainedChatPrivateCheckpointRestart(t *testing.T) {
	for _, bot := range []string{"", "chief"} {
		for _, uncertain := range []bool{false, true} {
			t.Run(fmt.Sprintf("bot=%s/uncertain=%t", bot, uncertain), func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "auth", "sessions.json")
				configure := func(c *RESTConfig) {
					c.LoginSessionFile = path
					c.Bots = stubBots{rec: &pb.BotRecord{Id: "chief", Owner: "user:alice", Enabled: true}}
				}
				runner := &checkpointChatRunner{uncertain: uncertain, ready: make(chan error, 1), release: make(chan struct{})}
				server := checkpointChatServer(t, runner, configure)
				t.Cleanup(func() { close(runner.release) })
				auth := http.Header{"Authorization": {"Bearer " + mintJWTWith(t, "alice@idp", nil)}}
				request := fmt.Sprintf(`{"id":"checkpoint","bot":%q,"message":"hello"}`, bot)
				response := checkpointChatRequest(t, server, http.MethodPost, "/v1/chat-turns", request, auth)
				if response.StatusCode != http.StatusAccepted {
					t.Fatalf("creation status: %d", response.StatusCode)
				}
				_ = response.Body.Close()
				select {
				case err := <-runner.ready:
					if err != nil {
						t.Fatal(err)
					}
				case <-time.After(time.Second):
					t.Fatal("checkpoint not saved")
				}
				file := filepath.Join(server.chatTurns.dir, chatTurnKey("alice", "checkpoint")+".turn")
				saved := readSavedChatTurn(t, server, file)
				var continuation pb.Continuation
				if err := proto.Unmarshal(saved.Checkpoint, &continuation); err != nil {
					t.Fatal(err)
				}
				if continuation.SpentUsd != 0.125 || continuation.ToolCalls != 2 || continuation.Messages[0].Content != "private execution evidence" || saved.CheckpointUncertain != uncertain {
					t.Fatal("private continuation lost across encoding")
				}
				// A fresh gateway reads the journal without asking the execution runner to replay it.
				restarted := checkpointChatServer(t, nil, configure)
				response = checkpointChatRequest(t, restarted, http.MethodGet, "/v1/chat-turns/checkpoint", "", auth)
				var public map[string]any
				if err := json.NewDecoder(response.Body).Decode(&public); err != nil {
					t.Fatal(err)
				}
				_ = response.Body.Close()
				if response.StatusCode != 200 || public["state"] != "interrupted" || public["checkpoint_available"] != true || (public["checkpoint_uncertain"] == true) != uncertain {
					t.Fatalf("checkpoint availability missing: %+v", public)
				}
				raw, err := json.Marshal(public)
				if err != nil {
					t.Fatal(err)
				}
				if bytes.Contains(raw, []byte("private execution evidence")) || bytes.Contains(raw, []byte("Checkpoint")) || bytes.Contains(raw, saved.Checkpoint) {
					t.Fatal("continuation leaked through public payload")
				}
				latest := restarted.chatTurns.discover("alice", bot, map[bool]string{true: "console"}[bot == ""])
				if latest.Turn == nil || !latest.Turn.CheckpointAvailable || restarted.chatTurns.get("bob", "checkpoint") != nil {
					t.Fatal("discovery lost checkpoint ownership")
				}
				foreign := checkpointChatRequest(t, restarted, http.MethodGet, "/v1/chat-turns/checkpoint", "", http.Header{"Authorization": {"Bearer " + mintJWTWith(t, "bob", nil)}})
				_ = foreign.Body.Close()
				if foreign.StatusCode != http.StatusNotFound {
					t.Fatal("foreign owner read a checkpoint")
				}
				if uncertain {
					server.chatTurns.stop("alice", "checkpoint")
				} else if err := server.chatTurns.event("alice", "checkpoint", "final", []byte(`{"reply":"done"}`)); err != nil {
					t.Fatal(err)
				}
				saved = readSavedChatTurn(t, server, file)
				if len(saved.Checkpoint) != 0 || saved.CheckpointUncertain {
					t.Fatal("completion retained private checkpoint")
				}
			})
		}
	}
}

func checkpointChatServer(t *testing.T, runner turn.Runner, configure func(*RESTConfig)) *Server {
	t.Helper()
	cfg := RESTConfig{JWTValidator: webAuthValidator(t), RequireAuth: true, Identity: identity.NewResolver(nil), Users: enrolledAlice(), Plan: &fakePlanService{}, Prompts: NewPromptRegistry(), DefaultScope: "public"}
	configure(&cfg)
	server := NewServer(cfg, runner)
	if err := server.chatTurns.open(t.Context(), cfg.LoginSessionFile); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(server.chatTurns.close)
	return server
}

func checkpointChatRequest(t *testing.T, server *Server, method, path, body string, headers http.Header) *http.Response {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header = headers.Clone()
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, r)
	return w.Result()
}

func TestRetainedChatCheckpointStorageFailure(t *testing.T) {
	runner := &checkpointChatRunner{ready: make(chan error, 1), release: make(chan struct{})}
	server := checkpointChatServer(t, runner, func(c *RESTConfig) { c.LoginSessionFile = filepath.Join(t.TempDir(), "auth", "sessions.json") })
	const want = "save chat checkpoint"
	runner.before = func() {
		if err := os.RemoveAll(server.chatTurns.dir); err != nil {
			t.Error(err)
			return
		}
		if err := os.WriteFile(server.chatTurns.dir, []byte("unavailable"), 0o600); err != nil {
			t.Error(err)
		}
	}
	auth := http.Header{"Authorization": {"Bearer " + mintJWTWith(t, "alice@idp", nil)}}
	response := checkpointChatRequest(t, server, http.MethodPost, "/v1/chat-turns", `{"id":"failure","message":"hello"}`, auth)
	_ = response.Body.Close()
	if response.StatusCode != http.StatusAccepted {
		t.Fatalf("creation status: %d", response.StatusCode)
	}
	select {
	case err := <-runner.ready:
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("want %s, got %v", want, err)
		}
	case <-time.After(time.Second):
		t.Fatal("checkpoint did not attempt storage")
	}
	server.chatTurns.wg.Wait()
	response = checkpointChatRequest(t, server, http.MethodGet, "/v1/chat-turns/failure", "", auth)
	got := readChatTurn(t, response)
	if activeChatTurn(got.State) || got.CheckpointAvailable || strings.Contains(string(got.Data), server.chatTurns.dir) || strings.Contains(string(got.Data), want) {
		t.Fatalf("failed checkpoint leaked details or continued: %+v", got)
	}
}

// An oversized checkpoint is dropped rather than failing the turn: the reply
// keeps running without a resumable checkpoint, and nothing resumable is
// stored for it.
func TestRetainedChatOversizedCheckpointDropped(t *testing.T) {
	runner := &checkpointChatRunner{
		content: strings.Repeat("s", chatCheckpointMaxBytes+1),
		ready:   make(chan error, 1),
		release: make(chan struct{}),
	}
	server := checkpointChatServer(t, runner, func(c *RESTConfig) { c.LoginSessionFile = filepath.Join(t.TempDir(), "auth", "sessions.json") })
	t.Cleanup(func() { close(runner.release) })
	auth := http.Header{"Authorization": {"Bearer " + mintJWTWith(t, "alice@idp", nil)}}
	response := checkpointChatRequest(t, server, http.MethodPost, "/v1/chat-turns", `{"id":"oversized","message":"hello"}`, auth)
	_ = response.Body.Close()
	if response.StatusCode != http.StatusAccepted {
		t.Fatalf("creation status: %d", response.StatusCode)
	}
	select {
	case err := <-runner.ready:
		if err != nil {
			t.Fatalf("oversized checkpoint must be dropped, not fail the turn: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("checkpoint not attempted")
	}
	response = checkpointChatRequest(t, server, http.MethodGet, "/v1/chat-turns/oversized", "", auth)
	got := readChatTurn(t, response)
	if !activeChatTurn(got.State) {
		t.Fatalf("turn must keep running after an oversized checkpoint is dropped, got %q", got.State)
	}
	if got.CheckpointAvailable {
		t.Fatal("an oversized checkpoint must not be resumable")
	}
}

func readSavedChatTurn(t *testing.T, server *Server, file string) savedChatTurn {
	t.Helper()
	sealed, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte("private execution evidence")) {
		t.Fatal("plaintext checkpoint on disk")
	}
	info, err := os.Stat(file)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal("checkpoint is not private")
	}
	plain, err := server.chatTurns.cipher.OpenTo(nil, sealed)
	if err != nil {
		t.Fatal(err)
	}
	var saved savedChatTurn
	if err := json.Unmarshal(plain, &saved); err != nil {
		t.Fatal(err)
	}
	return saved
}

func TestRetainedChatCheckpointShutdown(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth", "sessions.json")
	configure := func(c *RESTConfig) { c.LoginSessionFile = path }
	runner := &checkpointChatRunner{ready: make(chan error, 1), release: make(chan struct{})}
	server := checkpointChatServer(t, runner, configure)
	auth := http.Header{"Authorization": {"Bearer " + mintJWTWith(t, "alice@idp", nil)}}
	response := checkpointChatRequest(t, server, http.MethodPost, "/v1/chat-turns", `{"id":"shutdown","message":"hello"}`, auth)
	_ = response.Body.Close()
	if response.StatusCode != http.StatusAccepted {
		t.Fatalf("creation status: %d", response.StatusCode)
	}
	select {
	case err := <-runner.ready:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("checkpoint not saved")
	}
	server.chatTurns.close()
	restarted := checkpointChatServer(t, nil, configure)
	response = checkpointChatRequest(t, restarted, http.MethodGet, "/v1/chat-turns/shutdown", "", auth)
	got := readChatTurn(t, response)
	if got.State != "interrupted" || !got.CheckpointAvailable || got.CheckpointUncertain {
		t.Fatalf("shutdown lost the completed checkpoint: %+v", got)
	}
}

func readChatTurnError(t *testing.T, response *http.Response) string {
	t.Helper()
	defer func() { _ = response.Body.Close() }()
	var body struct {
		Error string `json:"error"`
	}
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	return body.Error
}

// resumeCheckpoint posts the resume route for the shared "checkpoint" turn id the resume tests use.
func resumeCheckpoint(t *testing.T, server *Server, headers http.Header) *http.Response {
	t.Helper()
	return checkpointChatRequest(t, server, http.MethodPost, "/v1/chat-turns/checkpoint/resume", "", headers)
}

func assertResumeRefused(t *testing.T, server *Server, headers http.Header, message string) {
	t.Helper()
	response := resumeCheckpoint(t, server, headers)
	if body := readChatTurnError(t, response); response.StatusCode != http.StatusConflict || body != message {
		t.Fatalf("resume refusal returned %d %q, want 409 %q", response.StatusCode, body, message)
	}
}

func TestRetainedChatResumeRefusedStates(t *testing.T) {
	auth := http.Header{"Authorization": {"Bearer " + mintJWTWith(t, "alice@idp", nil)}}
	t.Run("running", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "auth", "sessions.json")
		configure := func(c *RESTConfig) { c.LoginSessionFile = path }
		runner := &reconnectRunner{started: make(chan struct{}, 1), release: make(chan struct{}), cancelled: make(chan struct{})}
		server := checkpointChatServer(t, runner, configure)
		t.Cleanup(func() { close(runner.release) })
		response := checkpointChatRequest(t, server, http.MethodPost, "/v1/chat-turns", `{"id":"checkpoint","message":"hello"}`, auth)
		if response.StatusCode != http.StatusAccepted {
			t.Fatalf("creation status: %d", response.StatusCode)
		}
		_ = response.Body.Close()
		<-runner.started
		assertResumeRefused(t, server, auth, "This reply is not interrupted.")
	})
	t.Run("interrupted without a checkpoint", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "auth", "sessions.json")
		configure := func(c *RESTConfig) { c.LoginSessionFile = path }
		runner := &reconnectRunner{started: make(chan struct{}, 1), release: make(chan struct{}), cancelled: make(chan struct{})}
		server := checkpointChatServer(t, runner, configure)
		t.Cleanup(func() { close(runner.release) })
		response := checkpointChatRequest(t, server, http.MethodPost, "/v1/chat-turns", `{"id":"checkpoint","message":"hello"}`, auth)
		if response.StatusCode != http.StatusAccepted {
			t.Fatalf("creation status: %d", response.StatusCode)
		}
		_ = response.Body.Close()
		<-runner.started
		// A restart is the real path to an interrupted turn; it keeps the missing checkpoint.
		restarted := checkpointChatServer(t, nil, configure)
		assertResumeRefused(t, restarted, auth, "This reply has no checkpoint to resume from.")
	})
	t.Run("uncertain checkpoint", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "auth", "sessions.json")
		configure := func(c *RESTConfig) { c.LoginSessionFile = path }
		runner := &checkpointChatRunner{uncertain: true, ready: make(chan error, 1), release: make(chan struct{})}
		server := checkpointChatServer(t, runner, configure)
		t.Cleanup(func() { close(runner.release) })
		response := checkpointChatRequest(t, server, http.MethodPost, "/v1/chat-turns", `{"id":"checkpoint","message":"hello"}`, auth)
		if response.StatusCode != http.StatusAccepted {
			t.Fatalf("creation status: %d", response.StatusCode)
		}
		_ = response.Body.Close()
		select {
		case err := <-runner.ready:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(time.Second):
			t.Fatal("checkpoint not saved")
		}
		file := filepath.Join(server.chatTurns.dir, chatTurnKey("alice", "checkpoint")+".turn")
		restarted := checkpointChatServer(t, nil, configure)
		assertResumeRefused(t, restarted, auth, "An action may have run after the last checkpoint. Review the conversation and send a new message.")
		saved := readSavedChatTurn(t, server, file)
		if !saved.CheckpointUncertain || len(saved.Checkpoint) == 0 {
			t.Fatal("a refused claim consumed the uncertain checkpoint")
		}
	})
}

func TestRetainedChatResumeClaimsCheckpoint(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth", "sessions.json")
	configure := func(c *RESTConfig) { c.LoginSessionFile = path }
	runner := &checkpointChatRunner{ready: make(chan error, 1), release: make(chan struct{})}
	server := checkpointChatServer(t, runner, configure)
	t.Cleanup(func() { close(runner.release) })
	auth := http.Header{"Authorization": {"Bearer " + mintJWTWith(t, "alice@idp", nil)}}
	response := checkpointChatRequest(t, server, http.MethodPost, "/v1/chat-turns", `{"id":"checkpoint","message":"hello"}`, auth)
	if response.StatusCode != http.StatusAccepted {
		t.Fatalf("creation status: %d", response.StatusCode)
	}
	_ = response.Body.Close()
	select {
	case err := <-runner.ready:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("checkpoint not saved")
	}
	file := filepath.Join(server.chatTurns.dir, chatTurnKey("alice", "checkpoint")+".turn")
	if saved := readSavedChatTurn(t, server, file); len(saved.Checkpoint) == 0 {
		t.Fatal("test setup lost the checkpoint")
	}
	foreign := http.Header{"Authorization": {"Bearer " + mintJWTWith(t, "bob", nil)}}
	resumed := &blockingResumeRunner{entered: make(chan struct{}), release: make(chan struct{})}
	var releaseOnce sync.Once
	releaseResumed := func() { releaseOnce.Do(func() { close(resumed.release) }) }
	t.Cleanup(releaseResumed)
	restarted := checkpointChatServer(t, resumed, configure)
	response = checkpointChatRequest(t, restarted, http.MethodGet, "/v1/chat-turns/checkpoint", "", foreign)
	foreignGet := response.StatusCode
	_ = response.Body.Close()
	response = resumeCheckpoint(t, restarted, foreign)
	if text := readChatTurnError(t, response); foreignGet != http.StatusNotFound || response.StatusCode != foreignGet {
		t.Fatalf("foreign owner saw GET %d and resume %d %q; want both 404", foreignGet, response.StatusCode, text)
	}
	response = resumeCheckpoint(t, restarted, auth)
	if response.StatusCode != http.StatusAccepted {
		t.Fatalf("resume returned %d %q, want 202", response.StatusCode, readChatTurnError(t, response))
	}
	if got := readChatTurn(t, response); got.State != "running" || got.CheckpointAvailable {
		t.Fatalf("claimed turn returned %+v, want running without a checkpoint", got)
	}
	select {
	case <-resumed.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("resume never reached the runner's Resume")
	}
	if resumed.runs != 0 || resumed.resumes != 1 {
		t.Fatalf("resume ran the turn %d time(s) and resumed %d time(s), want Resume and no Run", resumed.runs, resumed.resumes)
	}
	if resumed.request.Spent.SpendUSD != 0.125 || resumed.request.Spent.ToolCalls != 2 {
		t.Fatalf("checkpoint spend not carried: %+v", resumed.request.Spent)
	}
	if len(resumed.prior) == 0 {
		t.Fatal("resume carried no saved messages")
	}
	if last := resumed.prior[len(resumed.prior)-1]; last.Role != "tool" || last.Content != "private execution evidence" {
		t.Fatalf("resume lost the saved tool result: %+v", resumed.prior)
	}
	saved := readSavedChatTurn(t, server, file)
	if len(saved.Checkpoint) != 0 || saved.CheckpointUncertain || saved.Turn.State != "running" {
		t.Fatalf("claim did not clear the checkpoint: %+v", saved.Turn.State)
	}
	response = checkpointChatRequest(t, restarted, http.MethodGet, "/v1/chat-turns/checkpoint", "", auth)
	if got := readChatTurn(t, response); got.State != "running" || got.CheckpointAvailable {
		t.Fatalf("claimed turn still offers a checkpoint: %+v", got)
	}
	assertResumeRefused(t, restarted, auth, "This reply is not interrupted.")
	releaseResumed()
	var completed chatTurn
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		completed = readChatTurn(t, checkpointChatRequest(t, restarted, http.MethodGet, "/v1/chat-turns/checkpoint", "", auth))
		if completed.State == "completed" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if completed.State != "completed" {
		t.Fatalf("resumed turn ended %q, want completed", completed.State)
	}
}

func TestRetainedChatResumeCorruptCheckpointFailsTheTurn(t *testing.T) {
	const resumeFailed = "This reply could not be resumed. Review the conversation and send a new message."
	path := filepath.Join(t.TempDir(), "auth", "sessions.json")
	configure := func(c *RESTConfig) { c.LoginSessionFile = path }
	runner := &checkpointChatRunner{ready: make(chan error, 1), release: make(chan struct{})}
	server := checkpointChatServer(t, runner, configure)
	t.Cleanup(func() { close(runner.release) })
	auth := http.Header{"Authorization": {"Bearer " + mintJWTWith(t, "alice@idp", nil)}}
	response := checkpointChatRequest(t, server, http.MethodPost, "/v1/chat-turns", `{"id":"checkpoint","message":"hello"}`, auth)
	if response.StatusCode != http.StatusAccepted {
		t.Fatalf("creation status: %d", response.StatusCode)
	}
	_ = response.Body.Close()
	select {
	case err := <-runner.ready:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("checkpoint not saved")
	}
	restarted := checkpointChatServer(t, nil, configure)
	// Invalid protobuf wire data stands in for a corrupted checkpoint; the claim
	// must still consume it, so a retry can never replay the same bytes.
	restarted.chatTurns.mu.Lock()
	restarted.chatTurns.entries[chatTurnKey("alice", "checkpoint")].checkpoint = []byte{0xff, 0xff, 0xff, 0xff}
	restarted.chatTurns.mu.Unlock()
	response = resumeCheckpoint(t, restarted, auth)
	if body := readChatTurnError(t, response); response.StatusCode != http.StatusInternalServerError || body != resumeFailed {
		t.Fatalf("corrupt resume returned %d %q, want 500 %q", response.StatusCode, body, resumeFailed)
	}
	got := readChatTurn(t, checkpointChatRequest(t, restarted, http.MethodGet, "/v1/chat-turns/checkpoint", "", auth))
	if got.State != "failed" || string(got.Data) != `{"message":"`+resumeFailed+`"}` {
		t.Fatalf("corrupt checkpoint turn = %+v, want failed carrying only the fixed message", got)
	}
	assertResumeRefused(t, restarted, auth, "This reply is not interrupted.")
}

func TestRetainedChatResumeTemporaryLimits(t *testing.T) {
	for _, busy := range []bool{true, false} {
		t.Run(fmt.Sprintf("busy=%t", busy), func(t *testing.T) {
			server := checkpointChatServer(t, nil, func(*RESTConfig) {})
			auth := http.Header{"Authorization": {"Bearer " + mintJWTWith(t, "alice@idp", nil)}}
			request := chatTurnRequest{ID: "checkpoint", Message: "hello", SessionID: "console"}
			server.chatTurns.entries[chatTurnKey("alice", "checkpoint")] = &chatTurn{
				chatTurnRequest: request,
				Owner:           "alice", State: "interrupted", checkpoint: []byte{1}, CreatedAt: time.Now(),
			}
			message := "chat turn capacity reached; retry later"
			if busy {
				request.ID = "newer"
				server.chatTurns.entries[chatTurnKey("alice", "newer")] = &chatTurn{
					chatTurnRequest: request, Owner: "alice", State: "running",
				}
				message = "a reply is already running for this conversation"
			} else {
				server.chatTurns.closed = true
			}
			response := resumeCheckpoint(t, server, auth)
			if body := readChatTurnError(t, response); response.StatusCode != http.StatusTooManyRequests || body != message {
				t.Fatalf("temporary resume refusal returned %d %q, want 429 %q", response.StatusCode, body, message)
			}
		})
	}
}

func TestRetainedChatResumeRespectsRunningLimits(t *testing.T) {
	interrupted := func() *chatTurn {
		request := chatTurnRequest{ID: "checkpoint", Message: "hello", SessionID: "console"}
		return &chatTurn{chatTurnRequest: request, Owner: "alice", State: "interrupted", checkpoint: []byte{1}, CreatedAt: time.Now()}
	}
	journal := newChatTurns()
	journal.entries[chatTurnKey("alice", "checkpoint")] = interrupted()
	busy := chatTurnRequest{ID: "newer", Message: "again", SessionID: "console"}
	journal.entries[chatTurnKey("alice", "newer")] = &chatTurn{chatTurnRequest: busy, Owner: "alice", State: "running"}
	if _, _, err := journal.claimResume("alice", "checkpoint", func() {}); !errors.Is(err, errChatConversationBusy) {
		t.Fatalf("claim beside a running reply in the same conversation = %v, want busy", err)
	}
	if left := journal.entries[chatTurnKey("alice", "checkpoint")]; left.State != "interrupted" || len(left.checkpoint) == 0 {
		t.Fatalf("a refused claim changed the turn: %+v", left)
	}

	closed := newChatTurns()
	closed.entries[chatTurnKey("alice", "checkpoint")] = interrupted()
	closed.closed = true
	if _, _, err := closed.claimResume("alice", "checkpoint", func() {}); !errors.Is(err, errChatCapacity) {
		t.Fatalf("claim after shutdown = %v, want capacity refusal", err)
	}
}

// interruptedChatTurn saves a checkpoint for a running turn; a gateway reopening the same
// journal finds it interrupted, as after a crash mid-reply.
func interruptedChatTurn(t *testing.T, request string, configure func(*RESTConfig)) {
	t.Helper()
	runner := &checkpointChatRunner{ready: make(chan error, 1), release: make(chan struct{})}
	server := checkpointChatServer(t, runner, configure)
	t.Cleanup(func() { close(runner.release) })
	auth := http.Header{"Authorization": {"Bearer " + mintJWTWith(t, "alice@idp", nil)}}
	response := checkpointChatRequest(t, server, http.MethodPost, "/v1/chat-turns", request, auth)
	_ = response.Body.Close()
	if response.StatusCode != http.StatusAccepted {
		t.Fatalf("creation status: %d", response.StatusCode)
	}
	select {
	case err := <-runner.ready:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("checkpoint not saved")
	}
}

func TestRetainedChatNewTurnSupersedesInterruptedCheckpoint(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth", "sessions.json")
	configure := func(c *RESTConfig) { c.LoginSessionFile = path }
	interruptedChatTurn(t, `{"id":"old","session_id":"s1","message":"hello"}`, configure)
	runner := &checkpointChatRunner{ready: make(chan error, 2), release: make(chan struct{})}
	restarted := checkpointChatServer(t, runner, configure)
	t.Cleanup(func() { close(runner.release) })
	auth := http.Header{"Authorization": {"Bearer " + mintJWTWith(t, "alice@idp", nil)}}
	available := func() bool {
		return readChatTurn(t, checkpointChatRequest(t, restarted, http.MethodGet, "/v1/chat-turns/old", "", auth)).CheckpointAvailable
	}
	if !available() {
		t.Fatal("test setup lost the checkpoint")
	}
	for _, step := range []struct {
		body string
		want bool
	}{
		{`{"id":"other","session_id":"s2","message":"elsewhere"}`, true},
		{`{"id":"new","session_id":"s1","message":"again"}`, false},
	} {
		response := checkpointChatRequest(t, restarted, http.MethodPost, "/v1/chat-turns", step.body, auth)
		_ = response.Body.Close()
		if response.StatusCode != http.StatusAccepted {
			t.Fatalf("creation status: %d", response.StatusCode)
		}
		if got := available(); got != step.want {
			t.Fatalf("after %s the old checkpoint is available=%t, want %t", step.body, got, step.want)
		}
	}
}

func TestRetainedChatResumeRefusedWhenUploadsAreGone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth", "sessions.json")
	configure := func(c *RESTConfig) { c.LoginSessionFile = path }
	interruptedChatTurn(t, `{"id":"checkpoint","message":"hello"}`, configure)
	resumed := &blockingResumeRunner{entered: make(chan struct{}), release: make(chan struct{})}
	restarted := checkpointChatServer(t, resumed, configure)
	t.Cleanup(func() { close(resumed.release) })
	// The upload the original message carried was swept while the turn sat interrupted.
	restarted.chatTurns.mu.Lock()
	restarted.chatTurns.entries[chatTurnKey("alice", "checkpoint")].UploadIDs = []string{"gone"}
	restarted.chatTurns.mu.Unlock()
	auth := http.Header{"Authorization": {"Bearer " + mintJWTWith(t, "alice@idp", nil)}}
	assertResumeRefused(t, restarted, auth, "The attached files are no longer available. Send the message again.")
	if got := readChatTurn(t, checkpointChatRequest(t, restarted, http.MethodGet, "/v1/chat-turns/checkpoint", "", auth)); !got.CheckpointAvailable {
		t.Fatal("a refused resume consumed the checkpoint")
	}
}

type expiringRunner struct{ turn.Runner }

func (expiringRunner) Run(ctx context.Context, _ turn.Request) (*turn.Response, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestRetainedChatTimeoutFailsRatherThanInterrupts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth", "sessions.json")
	server := checkpointChatServer(t, expiringRunner{}, func(c *RESTConfig) { c.LoginSessionFile = path })
	short := http.Header{"Authorization": {"Bearer " + mintJWTWith(t, "alice@idp", jwtlib.MapClaims{"exp": time.Now().Add(2 * time.Second).Unix()})}}
	response := checkpointChatRequest(t, server, http.MethodPost, "/v1/chat-turns", `{"id":"expiring","message":"hello"}`, short)
	_ = response.Body.Close()
	if response.StatusCode != http.StatusAccepted {
		t.Fatalf("creation status: %d", response.StatusCode)
	}
	auth := http.Header{"Authorization": {"Bearer " + mintJWTWith(t, "alice@idp", nil)}}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		got := readChatTurn(t, checkpointChatRequest(t, server, http.MethodGet, "/v1/chat-turns/expiring", "", auth))
		switch got.State {
		case "failed":
			return
		case "interrupted":
			t.Fatal("a credential expiry is an ordinary failure, not an interruption")
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("turn never ended")
}

func TestRetainedChatResumeDoesNotFold(t *testing.T) {
	for _, bot := range []string{"", "chief"} {
		t.Run("bot="+bot, func(t *testing.T) { resumeDoesNotFold(t, bot) })
	}
}

func resumeDoesNotFold(t *testing.T, bot string) {
	path := filepath.Join(t.TempDir(), "auth", "sessions.json")
	configure := func(c *RESTConfig) {
		c.LoginSessionFile = path
		c.QueueMode, c.QueueDebounce = QueueDebounce, 10*time.Millisecond
		c.Bots = stubBots{rec: &pb.BotRecord{Id: "chief", Owner: "user:alice", Enabled: true}}
	}
	request := `{"id":"checkpoint","session_id":"s1","message":"hello"}`
	if bot != "" {
		request = fmt.Sprintf(`{"id":"checkpoint","bot":%q,"message":"hello"}`, bot)
	}
	interruptedChatTurn(t, request, configure)
	resumed := &blockingResumeRunner{entered: make(chan struct{}), release: make(chan struct{})}
	restarted := checkpointChatServer(t, resumed, configure)
	// Registered after the server, so it runs first and the server's close need not wait.
	t.Cleanup(func() { close(resumed.release) })
	// Another turn holds the conversation and a plain message waits behind it: a folding
	// acquire would merge the resume into that waiter and drop the resumed reply.
	key := cacheKey(SessionRef{Channel: "rest", ChannelID: restSessionID("alice", "s1"), UserID: "alice"})
	if bot != "" {
		key = cacheKey(SessionRef{Channel: botChannel, ChannelID: bot, UserID: "alice"})
	}
	active, disposition := restarted.gate.acquire(t.Context(), key, "busy", "in flight", true)
	if disposition != Admitted {
		t.Fatalf("setup lease: %v", disposition)
	}
	queued := make(chan Disposition, 1)
	go func() {
		lease, d := restarted.gate.acquire(t.Context(), key, "queued", "queued text", false)
		if lease != nil {
			lease.Release()
		}
		queued <- d
	}()
	for waiting := false; !waiting; time.Sleep(time.Millisecond) {
		restarted.gate.mu.Lock()
		waiting = restarted.gate.sessions[key] != nil && len(restarted.gate.sessions[key].waiters) == 1
		restarted.gate.mu.Unlock()
	}
	auth := http.Header{"Authorization": {"Bearer " + mintJWTWith(t, "alice@idp", nil)}}
	response := resumeCheckpoint(t, restarted, auth)
	if response.StatusCode != http.StatusAccepted {
		t.Fatalf("resume returned %d %q, want 202", response.StatusCode, readChatTurnError(t, response))
	}
	_ = response.Body.Close()
	time.Sleep(50 * time.Millisecond)
	active.Release()
	if d := <-queued; d != Admitted {
		t.Fatalf("queued message disposition %v", d)
	}
	select {
	case <-resumed.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("the resumed reply was folded away instead of running")
	}
	for _, message := range resumed.prior {
		if strings.Contains(message.Content, "queued text") {
			t.Fatal("a later message was folded into the resumed turn")
		}
	}
}

// A message sent outside the retained-turn API moves the conversation on as well.
func TestMessageOnAnotherPathSupersedesInterruptedCheckpoint(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth", "sessions.json")
	configure := func(c *RESTConfig) { c.LoginSessionFile = path }
	interruptedChatTurn(t, `{"id":"old","session_id":"s1","message":"hello"}`, configure)
	restarted := checkpointChatServer(t, &resumeRecorder{}, configure)
	auth := http.Header{"Authorization": {"Bearer " + mintJWTWith(t, "alice@idp", nil)}}
	response := checkpointChatRequest(t, restarted, http.MethodPost, "/v1/messages", `{"message":"newer","session_id":"s1"}`, auth)
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("message status: %d", response.StatusCode)
	}
	if readChatTurn(t, checkpointChatRequest(t, restarted, http.MethodGet, "/v1/chat-turns/old", "", auth)).CheckpointAvailable {
		t.Fatal("a newer message on the session left the interrupted checkpoint resumable")
	}
}

// A reply that finished but could not be saved must not offer a resume of the run it completed.
func TestRetainedChatUnsavedReplyIsNotResumable(t *testing.T) {
	runner := &checkpointChatRunner{ready: make(chan error, 1), release: make(chan struct{})}
	server := checkpointChatServer(t, runner, func(c *RESTConfig) { c.LoginSessionFile = filepath.Join(t.TempDir(), "auth", "sessions.json") })
	auth := http.Header{"Authorization": {"Bearer " + mintJWTWith(t, "alice@idp", nil)}}
	response := checkpointChatRequest(t, server, http.MethodPost, "/v1/chat-turns", `{"id":"unsaved","message":"hello"}`, auth)
	_ = response.Body.Close()
	if err := <-runner.ready; err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(server.chatTurns.dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(server.chatTurns.dir, []byte("unavailable"), 0o600); err != nil {
		t.Fatal(err)
	}
	close(runner.release)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if got := server.chatTurns.get("alice", "unsaved"); got != nil && got.State == "interrupted" {
			if got.CheckpointAvailable {
				t.Fatal("an unsaved final reply left its checkpoint resumable")
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("unsaved reply never released the turn")
}

type elsewhereRunner struct{ blockingResumeRunner }

func (*elsewhereRunner) RunsElsewhere() bool { return true }

func TestRetainedChatResumeRefusedOnRemoteRunner(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth", "sessions.json")
	configure := func(c *RESTConfig) { c.LoginSessionFile = path }
	interruptedChatTurn(t, `{"id":"checkpoint","message":"hello"}`, configure)
	remote := &elsewhereRunner{blockingResumeRunner{entered: make(chan struct{}), release: make(chan struct{})}}
	restarted := checkpointChatServer(t, remote, configure)
	auth := http.Header{"Authorization": {"Bearer " + mintJWTWith(t, "alice@idp", nil)}}
	assertResumeRefused(t, restarted, auth, "This node cannot resume replies. Review the conversation and send a new message.")
	if remote.resumes != 0 || remote.runs != 0 {
		t.Fatal("a remote runner was handed a local checkpoint")
	}
}

func TestBotMessageOnAnotherPathSupersedesInterruptedCheckpoint(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth", "sessions.json")
	configure := func(c *RESTConfig) {
		c.LoginSessionFile = path
		c.Bots = stubBots{rec: &pb.BotRecord{Id: "chief", Owner: "user:alice", Enabled: true}}
	}
	interruptedChatTurn(t, `{"id":"old","bot":"chief","message":"hello"}`, configure)
	restarted := checkpointChatServer(t, &resumeRecorder{}, configure)
	emit := func(string, proto.Message) {}
	if err := restarted.runBotChat(t.Context(), &types.Claims{UserID: "alice"}, "chief", "newer", "", botChatJob{}, nil, func() (chatEmitter, error) { return emit, nil }, nil); err != nil {
		t.Fatal(err)
	}
	if got := restarted.chatTurns.get("alice", "old"); got == nil || got.CheckpointAvailable {
		t.Fatal("a newer bot message left the interrupted checkpoint resumable")
	}
}

// A shutting-down journal refuses further checkpoint writes, so the run cannot mark its last
// good checkpoint uncertain on the way out and the reply stays resumable.
func TestChatJournalShutdownKeepsCheckpointCertain(t *testing.T) {
	ctx, shutdown := context.WithCancel(t.Context())
	journal := newChatTurns()
	if err := journal.open(ctx, filepath.Join(t.TempDir(), "auth", "sessions.json")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(journal.close)
	if _, _, err := journal.create("alice", chatTurnRequest{ID: "turn", Message: "hello", SessionID: "console"}, func() {}); err != nil {
		t.Fatal(err)
	}
	if err := journal.checkpoint("alice", "turn", turn.EncodeContinuation(&turn.Continuation{Messages: []turn.Message{{Role: "tool", Content: "done", ToolCallID: "one"}}})); err != nil {
		t.Fatal(err)
	}
	shutdown()
	if err := journal.checkpoint("alice", "turn", nil); err == nil {
		t.Fatal("a shutting-down journal accepted a checkpoint change")
	}
	if err := journal.event("alice", "turn", "interrupted", chatErrorData("stopped")); err != nil {
		t.Fatal(err)
	}
	journal.wg.Done() // the turn's worker has returned
	if got := journal.get("alice", "turn"); !got.CheckpointAvailable || got.CheckpointUncertain {
		t.Fatalf("shutdown lost the certain checkpoint: %+v", got)
	}
}

func TestChatJournalRefusesResumeNearExpiry(t *testing.T) {
	journal := newChatTurns()
	request := chatTurnRequest{ID: "old", Message: "hello", SessionID: "console"}
	journal.entries[chatTurnKey("alice", "old")] = &chatTurn{chatTurnRequest: request, Owner: "alice", State: "interrupted", checkpoint: []byte{1},
		CreatedAt: time.Now().Add(-chatTurnTTL + chatTurnTimeout/2)}
	if _, _, err := journal.claimResume("alice", "old", func() {}); !errors.Is(err, errChatResumeExpired) {
		t.Fatalf("a resume that could outlive the record = %v, want expired", err)
	}
}

type outcomeRunner struct {
	turn.Runner
	server **Server
	err    error
	closed bool
}

func (r *outcomeRunner) Run(ctx context.Context, request turn.Request) (*turn.Response, error) {
	_, sink := turn.TakeCheckpointSink(ctx)
	if err := sink(turn.EncodeContinuation(&turn.Continuation{Request: request, Messages: []turn.Message{{Role: "tool", Content: "private", ToolCallID: "one"}}})); err != nil {
		return nil, err
	}
	if r.closed {
		(*r.server).chatTurns.mu.Lock()
		(*r.server).chatTurns.closed = true
		(*r.server).chatTurns.mu.Unlock()
	}
	return nil, r.err
}

func TestRetainedChatFailureEndsCheckpoint(t *testing.T) {
	for name, tc := range map[string]outcomeRunner{
		"runner error":           {err: errors.New("provider unavailable")},
		"lease lost at shutdown": {err: ErrLeaseLost, closed: true},
	} {
		t.Run(name, func(t *testing.T) {
			var server *Server
			runner := tc
			runner.server = &server
			server = checkpointChatServer(t, &runner, func(c *RESTConfig) { c.LoginSessionFile = filepath.Join(t.TempDir(), "auth", "sessions.json") })
			auth := http.Header{"Authorization": {"Bearer " + mintJWTWith(t, "alice@idp", nil)}}
			response := checkpointChatRequest(t, server, http.MethodPost, "/v1/chat-turns", `{"id":"ends","message":"hello"}`, auth)
			_ = response.Body.Close()
			file := filepath.Join(server.chatTurns.dir, chatTurnKey("alice", "ends")+".turn")
			deadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(deadline) {
				if got := server.chatTurns.get("alice", "ends"); got != nil && got.State != "running" && got.State != "queued" {
					if got.State != "failed" {
						t.Fatalf("turn ended %q, want failed", got.State)
					}
					if saved := readSavedChatTurn(t, server, file); len(saved.Checkpoint) != 0 {
						t.Fatal("a failed turn kept its private checkpoint on disk")
					}
					return
				}
				time.Sleep(5 * time.Millisecond)
			}
			t.Fatal("turn never ended")
		})
	}
}

// A fresh message that starts after a resume was claimed, but before the resumed run holds the
// conversation, makes the resumed run stop rather than continue a stale transcript.
func TestRetainedChatResumeOvertakenByNewerMessage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth", "sessions.json")
	configure := func(c *RESTConfig) { c.LoginSessionFile = path }
	interruptedChatTurn(t, `{"id":"checkpoint","session_id":"s1","message":"hello"}`, configure)
	resumed := &blockingResumeRunner{entered: make(chan struct{}), release: make(chan struct{})}
	restarted := checkpointChatServer(t, resumed, configure)
	t.Cleanup(func() { close(resumed.release) })
	key := cacheKey(SessionRef{Channel: "rest", ChannelID: restSessionID("alice", "s1"), UserID: "alice"})
	active, disposition := restarted.gate.acquire(t.Context(), key, "newer", "newer", true)
	if disposition != Admitted {
		t.Fatalf("setup lease: %v", disposition)
	}
	auth := http.Header{"Authorization": {"Bearer " + mintJWTWith(t, "alice@idp", nil)}}
	response := resumeCheckpoint(t, restarted, auth)
	if response.StatusCode != http.StatusAccepted {
		t.Fatalf("resume returned %d %q, want 202", response.StatusCode, readChatTurnError(t, response))
	}
	_ = response.Body.Close()
	// The newer message, already holding the lease, starts its turn.
	if err := restarted.chatTurns.supersede("alice", "", "s1"); err != nil {
		t.Fatal(err)
	}
	active.Release()
	var got chatTurn
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && got.State != "failed" {
		got = readChatTurn(t, checkpointChatRequest(t, restarted, http.MethodGet, "/v1/chat-turns/checkpoint", "", auth))
		time.Sleep(5 * time.Millisecond)
	}
	if got.State != "failed" || resumed.resumes != 0 || !strings.Contains(string(got.Data), "moved on") {
		t.Fatalf("an overtaken resume ran anyway: resumes=%d data=%s", resumed.resumes, got.Data)
	}
}

// A result that cannot be saved removes the stored record, so a restart cannot revive the
// running copy and offer to resume a reply that already failed.
func TestChatJournalUnsavedFailureCannotBeResumedAfterRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth", "sessions.json")
	journal := newChatTurns()
	if err := journal.open(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	if _, _, err := journal.create("alice", chatTurnRequest{ID: "turn", Message: "hello", SessionID: "console"}, func() {}); err != nil {
		t.Fatal(err)
	}
	if err := journal.checkpoint("alice", "turn", turn.EncodeContinuation(&turn.Continuation{Messages: []turn.Message{{Role: "tool", Content: "done", ToolCallID: "one"}}})); err != nil {
		t.Fatal(err)
	}
	// Malformed data cannot be encoded, standing in for a failed write.
	if err := journal.event("alice", "turn", "error", json.RawMessage("{broken")); err == nil {
		t.Fatal("an unencodable result was saved")
	}
	journal.wg.Done()
	journal.close()
	restarted := newChatTurns()
	if err := restarted.open(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(restarted.close)
	if got := restarted.get("alice", "turn"); got != nil && got.CheckpointAvailable {
		t.Fatalf("a failed reply became resumable after restart: %+v", got)
	}
}

// A message recorded by another gateway node never touches this node's journal, so the resume
// also checks the shared transcript and stops when it gained a message the checkpoint never saw,
// or when the shared transcript cannot be read and the local fallback proves nothing.
func TestRetainedChatResumeStopsWhenTranscriptMovedOn(t *testing.T) {
	for _, tc := range []struct {
		name  string
		store *laggingSessionStore
		want  string
	}{
		// Another node answered in the shared, durable transcript after the checkpoint was saved.
		{"newer", &laggingSessionStore{transcript: Transcript{Position: SessionPosition{CreatedAt: time.Now(), NextSeq: 3},
			Messages: []turn.Message{{Seq: 1, Role: "user", Content: "newer"}, {Seq: 2, Role: "assistant", Content: "answered elsewhere"}}}}, "moved on"},
		{"unreadable", &laggingSessionStore{loadErr: errors.New("store unavailable")}, "could not be checked"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "auth", "sessions.json")
			configure := func(c *RESTConfig) { c.LoginSessionFile = path }
			interruptedChatTurn(t, `{"id":"checkpoint","session_id":"s1","message":"hello"}`, configure)
			resumed := &blockingResumeRunner{entered: make(chan struct{}), release: make(chan struct{})}
			restarted := checkpointChatServer(t, resumed, configure)
			t.Cleanup(func() { close(resumed.release) })
			restarted.conv = newConversationLog(tc.store, nil, ConversationConfig{}, discardLogger())
			auth := http.Header{"Authorization": {"Bearer " + mintJWTWith(t, "alice@idp", nil)}}
			response := resumeCheckpoint(t, restarted, auth)
			if response.StatusCode != http.StatusAccepted {
				t.Fatalf("resume returned %d %q, want 202", response.StatusCode, readChatTurnError(t, response))
			}
			_ = response.Body.Close()
			var got chatTurn
			deadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(deadline) && got.State != "failed" {
				got = readChatTurn(t, checkpointChatRequest(t, restarted, http.MethodGet, "/v1/chat-turns/checkpoint", "", auth))
				time.Sleep(5 * time.Millisecond)
			}
			if got.State != "failed" || resumed.resumes != 0 || !strings.Contains(string(got.Data), tc.want) {
				t.Fatalf("a resume continued without a current transcript: state=%s resumes=%d data=%s", got.State, resumed.resumes, got.Data)
			}
		})
	}
}

func TestResumeComparesTheStartingHistoryNotTheCheckpointView(t *testing.T) {
	s := &Server{chatTurns: newChatTurns()}
	claim := func(seq uint64) context.Context {
		return context.WithValue(t.Context(), resumeClaimKey{}, resumeClaim{owner: "alice", historySeq: seq})
	}
	// The checkpoint's own messages may have been trimmed to nothing; the recorded start counts.
	if err := s.startedFrom(claim(4), "alice", Transcript{Messages: []turn.Message{{Seq: 3}, {Seq: 4}}}); err != nil {
		t.Fatalf("an unchanged transcript counted as moved on: %v", err)
	}
	if err := s.startedFrom(claim(4), "alice", Transcript{Messages: []turn.Message{{Seq: 4}, {Seq: 5}}}); !errors.Is(err, errResumeOvertaken) {
		t.Fatalf("a newer stored message was missed: %v", err)
	}
	s.chatTurns.entries[chatTurnKey("alice", "fresh")] = &chatTurn{State: "running"}
	if err := s.startedFrom(context.WithValue(t.Context(), retainedTurnKey{}, "fresh"), "alice", Transcript{Messages: []turn.Message{{Seq: 7}}}); err != nil || s.chatTurns.entries[chatTurnKey("alice", "fresh")].historySeq != 7 {
		t.Fatalf("a fresh turn did not record where it started: %v", err)
	}
}

// Overtaking is tracked on the claimed record itself, so fresh conversations add no state.
func TestFreshTurnOvertakesOnlyAClaimedResume(t *testing.T) {
	journal := newChatTurns()
	for _, id := range []string{"resumed", "fresh"} {
		record := &chatTurn{Owner: "alice", State: "running", resuming: id == "resumed"}
		record.SessionID = "s1"
		journal.entries[chatTurnKey("alice", id)] = record
	}
	for i := range 100 {
		if err := journal.supersede("alice", "", fmt.Sprint("other-", i)); err != nil {
			t.Fatal(err)
		}
	}
	if journal.movedOn("alice", "resumed") || len(journal.entries) != 2 {
		t.Fatalf("other conversations overtook the resume or added state: %d records", len(journal.entries))
	}
	if err := journal.supersede("alice", "", "s1"); err != nil {
		t.Fatal(err)
	}
	if !journal.movedOn("alice", "resumed") || journal.movedOn("alice", "fresh") {
		t.Fatal("a fresh turn did not overtake only the claimed resume")
	}
}
