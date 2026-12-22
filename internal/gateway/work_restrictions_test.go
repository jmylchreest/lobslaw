package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/console"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestWorkRestrictionsConsolePatchAndView(t *testing.T) {
	t.Parallel()
	for _, direct := range []bool{false, true} {
		t.Run(map[bool]string{false: "rest", true: "direct"}[direct], func(t *testing.T) {
			bots := &memBots{recs: map[string]*pb.BotRecord{"reader": {Id: "reader", Owner: "user:alice", Revision: 1, Enabled: true}}}
			backend := NewServer(RESTConfig{Bots: bots}, nil)
			claims := &types.Claims{UserID: "alice"}
			ctx := context.WithValue(t.Context(), forwardedConsoleIdentity{}, claims)
			ceilings := map[string]*pb.ToolCeiling{"worker": {Allow: []string{"read_file", "reversible"}, TrustedHandoff: true}}
			var view *pb.ConsoleBot
			if direct {
				out, err := backend.mutateConsoleOperations(ctx, &pb.MutateConsoleRequest{Operation: &pb.MutateConsoleRequest_UpdateBot{UpdateBot: &pb.ConsoleBotPatch{Id: "reader", Revision: new(uint64(1)), NotifyOwnerWhenExposed: new(true), MessageCeilings: &pb.ConsoleCeilings{Values: ceilings}}}})
				if err != nil {
					t.Fatal(err)
				}
				view = out.GetBot()
			} else {
				body := strings.NewReader(`{"revision":1,"notify_owner_when_exposed":true,"message_ceilings":{"worker":{"allow":["read_file","reversible"],"trusted_handoff":true}}}`)
				req := httptest.NewRequestWithContext(ctx, http.MethodPatch, "/v1/bots/reader", body)
				response := httptest.NewRecorder()
				backend.handleBots(response, req)
				if response.Code != http.StatusOK {
					t.Fatalf("PATCH returned %d: %s", response.Code, response.Body)
				}
				var out console.BotView
				if err := json.Unmarshal(response.Body.Bytes(), &out); err != nil {
					t.Fatal(err)
				}
				view = protoBotView(out)
			}
			if !proto.Equal(view.MessageCeilings["worker"], ceilings["worker"]) || !proto.Equal(bots.recs["reader"].MessageCeilings["worker"], ceilings["worker"]) {
				t.Fatal("console lost edge ceiling")
			}
			if !view.GetNotifyOwnerWhenExposed() || !bots.recs["reader"].GetNotifyOwnerWhenExposed() {
				t.Fatal("console lost notify setting")
			}
			other := &types.Claims{UserID: "bob"}
			if _, err := backend.consoleOperations().UpdateBot(ctx, other, "reader", console.BotPatch{Revision: new(bots.recs["reader"].Revision), MessageCeilings: &ceilings, NotifyOwnerWhenExposed: new(false)}); err == nil {
				t.Fatal("another owner changed exemption settings")
			}
			empty := map[string]*pb.ToolCeiling{}
			if _, err := backend.consoleOperations().UpdateBot(ctx, claims, "reader", console.BotPatch{Revision: new(bots.recs["reader"].Revision), MessageCeilings: &empty}); err != nil {
				t.Fatal(err)
			}
			if !bots.recs["reader"].GetNotifyOwnerWhenExposed() {
				t.Fatal("omitting notify setting cleared it")
			}
			if direct {
				out, err := backend.mutateConsoleOperations(ctx, &pb.MutateConsoleRequest{Operation: &pb.MutateConsoleRequest_UpdateBot{UpdateBot: &pb.ConsoleBotPatch{Id: "reader", Revision: new(bots.recs["reader"].Revision), NotifyOwnerWhenExposed: new(false)}}})
				if err != nil || out.GetBot().GetNotifyOwnerWhenExposed() {
					t.Fatalf("explicitly disabling notify exemption: %v, %v", out, err)
				}
			}
			if len(bots.recs["reader"].MessageCeilings) != 0 {
				t.Fatal("explicit removal failed")
			}
		})
	}
}
