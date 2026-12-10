package compute

import (
	"errors"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestOperatorReadSkipsOnlyExposureApproval(t *testing.T) {
	t.Parallel()
	read := &types.ToolDef{Name: "house.status", Path: "mcp:house.status", RiskTier: types.RiskCommunicating, OperatorRead: true}
	write := &types.ToolDef{Name: "house.restart", Path: "mcp:house.restart", RiskTier: types.RiskCommunicating}
	for _, tc := range []struct {
		name         string
		tool         *types.ToolDef
		restrictions *pb.WorkRestrictions
		want         error
	}{
		{name: "declared read", tool: read},
		{name: "undeclared tool", tool: write, want: ErrRequireConfirm},
		{name: "delegation ceiling", tool: read, restrictions: workCeiling(string(types.RiskReversible)), want: ErrPolicyDenied},
		{name: "flagged work", tool: read, restrictions: &pb.WorkRestrictions{Flagged: true}, want: ErrRequireConfirm},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := newAgentEnv(t)
			ctx := turn.WithRestrictions(turn.WithProvenance(t.Context(), turn.ProvenanceClean), tc.restrictions)
			turn.IncludeExposure(ctx, true, "web")
			err := env.executor.confirmTurnExposure(ctx, tc.tool)
			if (tc.want == nil && err != nil) || (tc.want != nil && !errors.Is(err, tc.want)) {
				t.Fatalf("confirmTurnExposure = %v, want %v", err, tc.want)
			}
		})
	}
}
