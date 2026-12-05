package gateway

import (
	"context"
	"testing"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestConsoleBotExposedActionsPatchAndView(t *testing.T) {
	bots := &memBots{recs: map[string]*pb.BotRecord{"worker": {Id: "worker", Owner: "user:alice", Revision: 1, Enabled: true}}}
	backend := NewServer(RESTConfig{Bots: bots}, nil)
	ctx := context.WithValue(t.Context(), forwardedConsoleIdentity{}, &types.Claims{UserID: "alice"})
	for _, mode := range []string{"deny", "off", "typo", ""} {
		t.Run(mode, func(t *testing.T) {
			rev := bots.recs["worker"].Revision
			out, err := backend.mutateConsoleOperations(ctx, &pb.MutateConsoleRequest{Operation: &pb.MutateConsoleRequest_UpdateBot{UpdateBot: &pb.ConsoleBotPatch{Id: "worker", Revision: &rev, ExposedActions: &mode}}})
			if err != nil {
				t.Fatal(err)
			}
			if bots.recs["worker"].ExposedActions != mode || out.GetBot().ExposedActions != mode {
				t.Fatalf("setting lost in mutation or view: %v", out)
			}
			rev = bots.recs["worker"].Revision
			name := "renamed"
			out, err = backend.mutateConsoleOperations(ctx, &pb.MutateConsoleRequest{Operation: &pb.MutateConsoleRequest_UpdateBot{UpdateBot: &pb.ConsoleBotPatch{Id: "worker", Revision: &rev, DisplayName: &name}}})
			if err != nil {
				t.Fatal(err)
			}
			if out.GetBot().ExposedActions != mode {
				t.Fatal("unrelated edit cleared setting")
			}
		})
	}
}
