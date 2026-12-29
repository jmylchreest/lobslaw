package gateway

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/hearth"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type hearthReportRunner struct{ requests chan turn.Request }

func (r hearthReportRunner) Run(_ context.Context, request turn.Request) (*turn.Response, error) {
	r.requests <- request
	return &turn.Response{Reply: "I can read the selected report."}, nil
}

func TestReportChatNeverFoldsIntoOrdinaryWaiter(t *testing.T) {
	for _, mode := range []QueueMode{QueueDebounce, QueueSmart} {
		t.Run(string(mode), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				runner := hearthReportRunner{requests: make(chan turn.Request, 2)}
				s := NewServer(RESTConfig{Bots: &memBots{recs: map[string]*pb.BotRecord{"fern": {Id: "fern", Owner: "user:alice", Enabled: true}}}, QueueMode: mode, QueueDebounce: time.Second}, runner)
				claims := &types.Claims{UserID: "alice"}
				key := cacheKey(SessionRef{Channel: botChannel, ChannelID: "fern", UserID: "alice"})
				held, d := s.gate.acquire(t.Context(), key, "held", "busy", true)
				if d != Admitted {
					t.Fatal(d)
				}
				done := make(chan error, 2)
				const report = "Authorized report body"
				for i, input := range []struct{ message, report string }{{"Ordinary question", ""}, {"Question about the file", report}} {
					go func() {
						done <- s.runBotChat(t.Context(), claims, "fern", input.message, input.report, botChatJob{}, nil, func() (chatEmitter, error) { return func(string, proto.Message) {}, nil }, nil)
					}()
					synctest.Wait()
					if s.gate.queueLen(key) != i+1 {
						held.Release()
						for range i + 1 {
							<-done
						}
						t.Fatal("report-bearing message was folded")
					}
				}
				held.Release()
				for range 2 {
					if err := <-done; err != nil {
						t.Fatal(err)
					}
				}
				ordinary, withReport := <-runner.requests, <-runner.requests
				if ordinary.Message != "Ordinary question" || withReport.Message != "Question about the file" || !strings.Contains(withReport.ConversationHistory[len(withReport.ConversationHistory)-1].Content, report) {
					t.Fatal("report was not delivered on its own turn")
				}
			})
		})
	}
}

func (r hearthReportRunner) Resume(ctx context.Context, request turn.Request, _ []turn.Message) (*turn.Response, error) {
	return r.Run(ctx, request)
}

func TestRetainedHearthReportReachesOnlyAuthorizedConversation(t *testing.T) {
	h, err := hearth.Open(t.TempDir(), hearth.Options{})
	if err != nil {
		t.Fatal(err)
	}
	const finding = "Quarterly plan comparison: the annual plan costs 20% less."
	const question = "What did you find?"
	id, err := h.PostDelivery(t.Context(), "user:alice", "fern", "hollow", "turn-1", "", "Pricing scan", finding, "scan.md", base64.StdEncoding.EncodeToString([]byte(finding)), false)
	if err != nil {
		t.Fatal(err)
	}

	runner := hearthReportRunner{requests: make(chan turn.Request, 2)}
	s := startWebREST(t, runner, func(c *RESTConfig) {
		c.Hearth = h
		c.Bots = &memBots{recs: map[string]*pb.BotRecord{
			"fern": {Id: "fern", Owner: "user:alice", Enabled: true},
			"pip":  {Id: "pip", Owner: "user:alice", Enabled: true},
		}}
	})
	auth := http.Header{"Authorization": {"Bearer " + mintJWTWith(t, "alice@idp", nil)}}
	submit := func(bot string) int {
		t.Helper()
		data, err := json.Marshal(map[string]any{
			"id": "report-" + bot, "bot": bot, "message": question,
			"report": map[string]any{"id": id, "version": 1},
		})
		if err != nil {
			t.Fatal(err)
		}
		response := doJSON(t, http.MethodPost, webBaseURL(s)+"/v1/chat-turns", string(data), auth)
		defer func() { _ = response.Body.Close() }()
		return response.StatusCode
	}
	if code := submit("pip"); code != http.StatusNotFound {
		t.Fatalf("wrong author received status %d", code)
	}
	if code := submit("fern"); code != http.StatusAccepted {
		t.Fatalf("follow-up received status %d", code)
	}
	select {
	case request := <-runner.requests:
		if request.BotID != "fern" || request.Message != question {
			t.Fatalf("unexpected conversation or message: %+v", request)
		}
		if len(request.ConversationHistory) != 1 || !strings.Contains(request.ConversationHistory[0].Content, finding) || !strings.Contains(request.ConversationHistory[0].Content, "Pricing scan (version 1)") {
			t.Fatalf("saved report missing from model input: %+v", request.ConversationHistory)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("follow-up did not reach the runner")
	}
	if completed := awaitChatTurn(t, s, "report-fern", "completed", auth); !strings.Contains(string(completed.Data), "I can read the selected report.") {
		t.Fatalf("unexpected reply: %s", completed.Data)
	}
}
