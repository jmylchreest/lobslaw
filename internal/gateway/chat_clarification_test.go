package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

type clarificationRunner struct{ reconnectRunner }

func (r *clarificationRunner) Run(ctx context.Context, req turn.Request) (*turn.Response, error) {
	r.calls.Add(1)
	answer, err := req.Clarifier.AskOnce(ctx, turn.Question{Text: "Which period?", Options: []string{"Monthly", "Annual"}})
	if err != nil {
		return nil, err
	}
	return &turn.Response{Reply: "Using " + answer}, nil
}

func TestRetainedChatClarification(t *testing.T) {
	runner := &clarificationRunner{}
	transcript := &uploadTranscript{}
	server := startWebREST(t, runner, func(c *RESTConfig) {
		c.Transcripts = transcript
		c.Bots = stubBots{rec: &pb.BotRecord{Id: "chief", Owner: "user:alice", Enabled: true}}
	})
	auth := http.Header{"Authorization": {"Bearer " + mintJWTWith(t, "alice@idp", nil)}}
	foreign := http.Header{"Authorization": {"Bearer " + mintJWTWith(t, "bob", nil)}}
	post := func(path, body string, h http.Header, want int) {
		t.Helper()
		resp := doJSON(t, http.MethodPost, webBaseURL(server)+"/v1/chat-turns"+path, body, h)
		_ = resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("%s: got %d want %d", path, resp.StatusCode, want)
		}
	}
	post("", `{"id":"answer","bot":"chief","message":"Compare","allow_questions":true}`, auth, 202)
	pending := awaitChatTurn(t, server, "answer", "waiting", auth)
	if pending.Event != "needs_answer" || pending.Clarification == nil || pending.Clarification.Text != "Which period?" {
		t.Fatalf("pending: %+v", pending)
	}
	const path = "/answer/answer"
	body := `{"answer_id":"response","text":"Both","question_id":"` + pending.Clarification.ID + `"}`
	post(path, body, foreign, 404)
	post(path, strings.Replace(body, "Both", " ", 1), auth, 400)
	post(path, strings.Replace(body, pending.Clarification.ID, "old", 1), auth, 409)
	post(path, body, auth, 200)
	final := awaitChatTurn(t, server, "answer", "completed", auth)
	post(path, body, auth, 200)
	post(path, strings.Replace(body, "Both", "Monthly", 1), auth, 409)
	if runner.calls.Load() != 1 || !strings.Contains(string(final.Data), "Using Both") {
		t.Fatalf("unexpected response %s", final.Data)
	}
	var reply struct {
		TurnID string `json:"turnId"`
	}
	if err := json.Unmarshal(final.Data, &reply); err != nil || reply.TurnID == "" {
		t.Fatalf("missing durable turn ID: %s", final.Data)
	}
	transcript.turnID = reply.TurnID
	resp := doJSON(t, http.MethodGet, webBaseURL(server)+"/v1/sessions/bot:chief?chat=1", "", auth)
	defer func() { _ = resp.Body.Close() }()
	var view struct {
		Messages []struct{ Clarification *turn.Clarification }
	}
	if err := json.NewDecoder(resp.Body).Decode(&view); err != nil || len(view.Messages) != 1 {
		t.Fatalf("chat transcript unavailable: %v", err)
	}
	if q := view.Messages[0].Clarification; q == nil || q.ID != pending.Clarification.ID || q.Answer == nil || q.Answer.Text != "Both" {
		t.Fatal("missing answer receipt in transcript")
	}
	if len(server.chatTurns.transcriptMetadata("bob", "chief")) > 0 {
		t.Fatal("another user matched an answer receipt")
	}
}

func TestClarificationStopAndExpiry(t *testing.T) {
	for _, stop := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			j := newChatTurns()
			req := chatTurnRequest{ID: "one", Bot: "chief", AllowQuestions: true}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if _, _, err := j.create("alice", req, cancel); err != nil {
				t.Fatal(err)
			}
			defer j.wg.Done()
			done := make(chan error, 1)
			go func() {
				_, err := j.clarifier("alice", req).AskOnce(ctx, turn.Question{Text: "Period?"})
				done <- err
			}()
			synctest.Wait()
			if err := j.event("alice", "one", "working", json.RawMessage(`{}`)); err != nil {
				t.Fatal(err)
			}
			pending := j.get("alice", "one")
			if pending.Event != "needs_answer" {
				t.Fatal("heartbeat removed question")
			}
			if stop {
				j.stop("alice", "one")
			} else {
				time.Sleep(DefaultPromptTTL + time.Second)
			}
			if err := <-done; err == nil {
				t.Fatal("resumed without an answer")
			}
			if ok, _ := j.answer("alice", "one", turn.Answer{QuestionID: pending.Clarification.ID, AnswerID: "late", Text: "Both"}); ok {
				t.Fatal("accepted late answer")
			}
		})
	}
}

func TestQuestionHasOneWinner(t *testing.T) {
	j := newChatTurns()
	if _, _, err := j.create("alice", chatTurnRequest{ID: "one", Bot: "chief"}, func() {}); err != nil {
		t.Fatal(err)
	}
	defer j.wg.Done()
	wait := &answerWaiter{ctx: t.Context(), ready: make(chan string, 2)}
	q := &turn.Clarification{ID: "q", ExpiresAt: time.Now().Add(time.Minute)}
	if err := j.waitForAnswer(chatTurnKey("alice", "one"), q, wait); err != nil {
		t.Fatal(err)
	}
	results := make(chan bool, 2)
	for _, choice := range []string{"Monthly", "Annual"} {
		go func() {
			ok, err := j.answer("alice", "one", turn.Answer{QuestionID: q.ID, AnswerID: choice, Text: choice})
			if err != nil {
				t.Error(err)
			}
			results <- ok
		}()
	}
	first, second := <-results, <-results
	if first == second || len(wait.ready) != 1 {
		t.Fatal("expected exactly one successful answer")
	}
	if got := j.get("alice", "one"); got.State != "running" || got.Clarification.Answer.Text != <-wait.ready {
		t.Fatal("delivered answer differs from receipt")
	}
}

func TestQuestionInterruptedOnRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions.json")
	j := newChatTurns()
	if err := j.open(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	if _, _, err := j.create("alice", chatTurnRequest{ID: "one", Bot: "chief"}, func() {}); err != nil {
		t.Fatal(err)
	}
	defer j.wg.Done()
	q := &turn.Clarification{ID: "q", ExpiresAt: time.Now().Add(time.Minute)}
	if err := j.waitForAnswer(chatTurnKey("alice", "one"), q, &answerWaiter{ctx: t.Context(), ready: make(chan string, 1)}); err != nil {
		t.Fatal(err)
	}
	reopened := newChatTurns()
	if err := reopened.open(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	if got := reopened.get("alice", "one"); got == nil || got.State != "interrupted" {
		t.Fatal("question survived restart as active")
	}
	if ok, err := reopened.answer("alice", "one", turn.Answer{QuestionID: "q", AnswerID: "a", Text: "Yes"}); ok || err != nil {
		t.Fatal("stale question answered")
	}
}

func TestClarificationSaveFailureDoesNotDeliver(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions.json")
	j := newChatTurns()
	if err := j.open(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	if _, _, err := j.create("alice", chatTurnRequest{ID: "one", Bot: "chief"}, func() {}); err != nil {
		t.Fatal(err)
	}
	defer j.wg.Done()
	q := &turn.Clarification{ID: "q", ExpiresAt: time.Now().Add(time.Minute)}
	wait := &answerWaiter{ctx: t.Context(), ready: make(chan string, 3)}
	key := chatTurnKey("alice", "one")
	if err := j.waitForAnswer(key, q, wait); err != nil {
		t.Fatal(err)
	}
	// Block atomic replacement even when the test runs with elevated privileges.
	record := filepath.Join(j.dir, key+".turn")
	if err := os.Rename(record, record+".pending"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(record, 0700); err != nil {
		t.Fatal(err)
	}
	a := turn.Answer{QuestionID: q.ID, AnswerID: "a", Text: "Both"}
	if ok, err := j.answer("alice", "one", a); ok || err == nil {
		t.Fatalf("failed write accepted: %v %v", ok, err)
	}
	if got := j.get("alice", "one"); got.State != "waiting" || got.Clarification.Answer != nil || len(wait.ready) != 0 {
		t.Fatal("failed write changed state or woke the worker")
	}
	if err := os.Remove(record); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(record+".pending", record); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if ok, err := j.answer("alice", "one", a); err != nil || !ok {
			t.Fatalf("retry failed: %v %v", ok, err)
		}
	}
	if len(wait.ready) != 1 || <-wait.ready != a.Text {
		t.Fatal("expected exactly one delivery")
	}
	reopened := newChatTurns()
	if err := reopened.open(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	if got := reopened.get("alice", "one"); got == nil || got.Clarification == nil || got.Clarification.Answer == nil || *got.Clarification.Answer != a {
		t.Fatal("missing durable answer receipt")
	}
}
