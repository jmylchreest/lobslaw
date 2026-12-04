package memory

import (
	"time"

	"google.golang.org/protobuf/proto"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// CommitmentCancellation prepares a revision-checked cancellation of a
// pending commitment with no live claim. The caller authenticates its owner.
// Preserving the record lets chat keep showing the cancelled receipt.
func CommitmentCancellation(c *pb.AgentCommitment, now time.Time) ([]byte, error) {
	if c.GetStatus() != "pending" || CommitmentClaimLive(c, now) {
		return nil, ErrClaimConflict
	}
	next := proto.CloneOf(c)
	next.Status = "cancelled"
	next.ClaimedBy, next.ClaimExpiresAt = "", nil
	return proto.Marshal(&pb.LogEntry{Op: pb.LogOp_LOG_OP_CLAIM, Id: c.Id, ExpectedRevision: &c.Revision, ExpectedClaimer: c.ClaimedBy,
		Payload: &pb.LogEntry_Commitment{Commitment: next}})
}

// CommitmentClaimLive treats claims without a recorded expiry as live.
func CommitmentClaimLive(c *pb.AgentCommitment, now time.Time) bool {
	return c.GetClaimedBy() != "" && (c.GetClaimExpiresAt() == nil || !c.GetClaimExpiresAt().AsTime().Before(now))
}
