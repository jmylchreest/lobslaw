package gateway

import (
	"context"
	"slices"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestConsoleBotModelRoleNamesAConfiguredChain(t *testing.T) {
	bots := &memBots{recs: map[string]*pb.BotRecord{"worker": {Id: "worker", Owner: "user:alice", Revision: 1, Enabled: true}}}
	backend := NewServer(RESTConfig{Bots: bots, Config: &ConfigView{Compute: ConfigComputeView{Chains: []string{"claude"}}}}, nil)
	ctx := context.WithValue(t.Context(), forwardedConsoleIdentity{}, &types.Claims{UserID: "alice"})
	for _, tc := range []struct {
		role string
		ok   bool
	}{{role: "claude", ok: true}, {role: "gone"}, {role: "", ok: true}} {
		t.Run(tc.role, func(t *testing.T) {
			before := bots.recs["worker"].ModelRole
			rev := bots.recs["worker"].Revision
			out, err := backend.mutateConsoleOperations(ctx, &pb.MutateConsoleRequest{Operation: &pb.MutateConsoleRequest_UpdateBot{UpdateBot: &pb.ConsoleBotPatch{Id: "worker", Revision: &rev, ModelRole: &tc.role}}})
			if !tc.ok {
				if status.Code(err) != codes.InvalidArgument || bots.recs["worker"].ModelRole != before {
					t.Fatalf("unknown chain accepted: %v / %q", err, bots.recs["worker"].ModelRole)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if bots.recs["worker"].ModelRole != tc.role || out.GetBot().ModelRole != tc.role || !slices.Equal(out.GetBot().ModelRoleChoices, []string{"claude"}) {
				t.Fatalf("model_role lost in mutation or view: %v", out)
			}
		})
	}
}
