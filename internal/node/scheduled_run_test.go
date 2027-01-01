package node

import (
	"testing"

	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestScheduledRunFailedJudgesTheLastExecutedCall(t *testing.T) {
	failed := &pb.TurnToolInvocation{ExecutionStatus: turn.ReceiptExecuted, ExitCode: 1, Error: "404"}
	worked := &pb.TurnToolInvocation{ExecutionStatus: turn.ReceiptExecuted}
	refused := &pb.TurnToolInvocation{ExecutionStatus: turn.ReceiptRefused, ExitCode: 2}
	for name, tc := range map[string]struct {
		receipts []*pb.TurnToolInvocation
		want     bool
	}{
		"recovered":       {[]*pb.TurnToolInvocation{failed, worked}, false},
		"ended failing":   {[]*pb.TurnToolInvocation{worked, failed}, true},
		"refusal not run": {[]*pb.TurnToolInvocation{worked, refused}, false},
		"no calls":        {nil, false},
	} {
		if got := scheduledRunFailed(tc.receipts); got != tc.want {
			t.Errorf("%s: got %v", name, got)
		}
	}
}
