package gateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

type localOnlyReplyRunner struct{ conversationalBotRunner }

func (r *localOnlyReplyRunner) Run(ctx context.Context, req turn.Request) (*turn.Response, error) {
	resp, err := r.conversationalBotRunner.Run(ctx, req)
	if err == nil {
		resp.WorkRestrictions = &pb.WorkRestrictions{LocalOnly: true}
	}
	return resp, err
}

func TestConversationNextTurnRestoresLocalOnly(t *testing.T) {
	t.Parallel()
	for _, bot := range []bool{false, true} {
		runner := &localOnlyReplyRunner{}
		srv := NewServer(RESTConfig{JWTValidator: webAuthValidator(t), RequireAuth: true, Identity: identity.NewResolver(nil), Users: enrolledAlice(), Plan: &fakePlanService{}, Prompts: NewPromptRegistry(), DefaultScope: "public", Bots: stubBots{rec: &pb.BotRecord{Id: "coordinator", Owner: "user:alice", Enabled: true}}}, runner)
		mux := http.NewServeMux()
		srv.registerRoutes(mux)
		path, body := "/v1/messages", `{"message":"hello","session_id":"sticky"}`
		if bot {
			path, body = "/v1/bots/coordinator/messages", `{"message":"hello"}`
		}
		token := mintJWTWith(t, "alice@idp", nil)
		for i := range 2 {
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)).WithContext(t.Context())
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Content-Type", "application/json")
			resp := httptest.NewRecorder()
			mux.ServeHTTP(resp, req)
			if resp.Code != http.StatusOK {
				t.Fatalf("turn %d: status=%d body=%s", i, resp.Code, resp.Body.String())
			}
		}
		req := runner.lastRequest()
		if !req.WorkRestrictions.GetLocalOnly() || len(req.ConversationHistory) == 0 {
			t.Fatalf("bot=%v: history was replayed without local-only: %+v", bot, req)
		}
	}
}
