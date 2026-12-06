package gateway

import (
	"context"
	"encoding/json"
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
			ceilings := map[string]*pb.ToolCeiling{"worker": {Allow: []string{"read_file", "reversible"}}}
			var view *pb.ConsoleBot
			if direct {
				out, err := backend.mutateConsoleOperations(ctx, &pb.MutateConsoleRequest{Operation: &pb.MutateConsoleRequest_UpdateBot{UpdateBot: &pb.ConsoleBotPatch{Id: "reader", Revision: new(uint64(1)), MessageCeilings: &pb.ConsoleCeilings{Values: ceilings}}}})
				if err != nil {
					t.Fatal(err)
				}
				view = out.GetBot()
			} else {
				var patch console.BotPatch
				if err := json.Unmarshal([]byte(`{"revision":1,"message_ceilings":{"worker":{"allow":["read_file","reversible"]}}}`), &patch); err != nil {
					t.Fatal(err)
				}
				out, err := backend.consoleOperations().UpdateBot(ctx, claims, "reader", patch)
				if err != nil {
					t.Fatal(err)
				}
				view = protoBotView(out)
			}
			if !proto.Equal(view.MessageCeilings["worker"], ceilings["worker"]) || !proto.Equal(bots.recs["reader"].MessageCeilings["worker"], ceilings["worker"]) {
				t.Fatal("console lost edge ceiling")
			}
			other := &types.Claims{UserID: "bob"}
			if _, err := backend.consoleOperations().UpdateBot(ctx, other, "reader", console.BotPatch{Revision: new(bots.recs["reader"].Revision), MessageCeilings: &ceilings}); err == nil {
				t.Fatal("another owner changed ceiling")
			}
			empty := map[string]*pb.ToolCeiling{}
			if _, err := backend.consoleOperations().UpdateBot(ctx, claims, "reader", console.BotPatch{Revision: new(bots.recs["reader"].Revision), MessageCeilings: &empty}); err != nil {
				t.Fatal(err)
			}
			if len(bots.recs["reader"].MessageCeilings) != 0 {
				t.Fatal("explicit removal failed")
			}
		})
	}
}
