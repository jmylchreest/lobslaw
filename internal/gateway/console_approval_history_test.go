package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

type approvalHistoryRunner struct{ resumes atomic.Int32 }

func (r *approvalHistoryRunner) Run(_ context.Context, req turn.Request) (*turn.Response, error) {
	return &turn.Response{NeedsConfirmation: true, ConfirmationAction: "github:comment", ConfirmationResource: "alice/repo#863 sha256:binding", ConfirmationReason: "comment on alice/repo #863\nExact comment.", ConfirmationPreview: &pb.ApprovalPreview{Label: "comment on", Target: "alice/repo #863", Body: "Exact comment."}, Messages: []turn.Message{{Role: "user", Content: req.Message}, {Role: "assistant", ToolCalls: []turn.ToolCall{{ID: "call", Name: "github_comment"}}}, {Role: "tool", ToolCallID: "call", Content: "approval required"}}}, nil
}
func (r *approvalHistoryRunner) Resume(_ context.Context, _ turn.Request, prior []turn.Message) (*turn.Response, error) {
	r.resumes.Add(1)
	return &turn.Response{Reply: "Posted the comment.", Messages: append(prior, turn.Message{Role: "assistant", Content: "Posted the comment."})}, nil
}

func TestResolvedBotApprovalRetainsConversationAndJournal(t *testing.T) {
	t.Parallel()
	for _, approve := range []bool{false, true} {
		decision := "denied"
		if approve {
			decision = "approved"
		}
		t.Run(decision, func(t *testing.T) {
			t.Parallel()
			runner := &approvalHistoryRunner{}
			store := newFakeSessionStore()
			journalPath := filepath.Join(t.TempDir(), "logins.json")
			server := startWebREST(t, runner, func(c *RESTConfig) {
				c.Bots = stubBots{rec: &pb.BotRecord{Id: "reviewer", DisplayName: "Code Reviewer", Owner: "user:alice", Enabled: true}}
				c.Sessions = store
				c.LoginSessionFile = journalPath
			})
			auth := http.Header{"Authorization": {"Bearer " + mintJWTWith(t, "alice@idp", nil)}}
			response := doJSON(t, http.MethodPost, webBaseURL(server)+"/v1/chat-turns", `{"id":"approval-history","bot":"reviewer","message":"Post the exact comment."}`, auth)
			if response.StatusCode != http.StatusAccepted {
				t.Fatal(response.StatusCode)
			}
			_ = response.Body.Close()
			waiting := awaitChatTurn(t, server, "approval-history", "waiting", auth)
			var ask pb.ConsoleConfirmation
			if err := protojson.Unmarshal(waiting.Data, &ask); err != nil {
				t.Fatal(err)
			}
			if ask.Preview.GetActor() != "Code Reviewer" || ask.Preview.GetBody() != "Exact comment." {
				t.Fatalf("preview lost: %v", &ask)
			}
			body, _ := json.Marshal(map[string]bool{"approve": approve})
			answer := doJSON(t, http.MethodPost, webBaseURL(server)+"/v1/prompts/"+ask.PromptId+"/resolve", string(body), auth)
			if answer.StatusCode != http.StatusOK {
				t.Fatal(answer.StatusCode)
			}
			_ = answer.Body.Close()
			completed := awaitChatTurn(t, server, "approval-history", "completed", auth)
			var reply pb.ConsoleBotReply
			if err := protojson.Unmarshal(completed.Data, &reply); err != nil {
				t.Fatal(err)
			}
			wantText := approvalDeniedReply
			wantResumes := int32(0)
			if approve {
				wantText, wantResumes = "Posted the comment.", 1
			}
			if reply.Text != wantText || reply.TurnId == "" || runner.resumes.Load() != wantResumes || len(reply.Approvals) != 1 || reply.Approvals[0].Decision != decision {
				t.Fatalf("unfinished decision: %v", &reply)
			}
			// A fresh conversation cache must recover both the question and the final answer.
			fresh := newConversationLog(store, nil, ConversationConfig{}, nil)
			messages := fresh.Load(t.Context(), SessionRef{Channel: botChannel, ChannelID: "reviewer", UserID: "alice"}).Messages
			if len(messages) != 4 || messages[0].Content != "Post the exact comment." || messages[3].Content != wantText || len(messages[3].Approvals) != 1 || !proto.Equal(messages[3].Approvals[0], reply.Approvals[0]) {
				t.Fatalf("lost transcript after reload: %+v", messages)
			}
			// The encrypted reconnect journal must retain the same visible outcome after reopening.
			reopened := newChatTurns()
			if err := reopened.open(t.Context(), journalPath); err != nil {
				t.Fatal(err)
			}
			saved := reopened.get("alice", "approval-history")
			if saved == nil || saved.State != "completed" || saved.Message != completed.Message || string(saved.Data) != string(completed.Data) {
				t.Fatalf("lost journal outcome: %+v", saved)
			}
		})
	}
}
