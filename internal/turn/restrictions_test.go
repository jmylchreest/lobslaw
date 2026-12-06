package turn

import (
	"testing"

	"google.golang.org/protobuf/proto"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestWorkRestrictionsContinuation(t *testing.T) {
	t.Parallel()
	saved := &pb.WorkRestrictions{Flagged: true, Ceilings: []*pb.ToolCeiling{{Allow: []string{"read"}, Sender: "a", Recipient: "b"}}}
	ctx := WithRestrictions(t.Context(), saved)
	saved.Ceilings[0].Allow[0] = "write"
	copy := RestrictionsFrom(ctx)
	copy.Ceilings[0].Allow[0] = "write"
	child := WithRestrictions(ctx, nil)
	if CeilingRefusal(child, "write", types.RiskReversible) == "" {
		t.Fatal("caller mutated or cleared restrictions")
	}
	encoded := EncodeContinuation(&Continuation{Request: Request{WorkRestrictions: RestrictionsFrom(ctx)}})
	decoded, err := DecodeContinuation(encoded, BudgetCaps{})
	if err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(decoded.Request.WorkRestrictions, RestrictionsFrom(ctx)) {
		t.Fatal("continuation dropped runner-owned restrictions")
	}
	if CeilingRefusal(WithRestrictions(t.Context(), decoded.Request.WorkRestrictions), "write", types.RiskReversible) == "" {
		t.Fatal("resumed work widened")
	}
}
