package memory

import (
	"google.golang.org/protobuf/proto"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// CommitmentCancellation prepares a revision-checked cancellation of a
// pending, unclaimed commitment. The caller must authenticate its owner.
// Preserving the record lets chat keep showing the cancelled receipt.
func CommitmentCancellation(c *pb.AgentCommitment) ([]byte, error) {
	if c.GetStatus() != "pending" || c.GetClaimedBy() != "" {
		return nil, ErrClaimConflict
	}
	next := proto.CloneOf(c)
	next.Status = "cancelled"
	return proto.Marshal(&pb.LogEntry{Op: pb.LogOp_LOG_OP_CLAIM, Id: c.Id, ExpectedRevision: &c.Revision,
		Payload: &pb.LogEntry_Commitment{Commitment: next}})
}
