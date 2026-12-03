package node

import (
	"context"

	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/memory"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func (n *Node) hearthSkillProposer() func(context.Context, string, string, string) (string, error) {
	if n.selfTaught == nil {
		return nil
	}
	return func(ctx context.Context, bot, name, steps string) (string, error) {
		rec, err := n.selfTaught.Propose(ctx, &pb.SelfTaughtRecord{Owner: identity.Bot(bot).String(), Name: name, Body: steps,
			Kind: pb.SelfTaughtKind_SELF_TAUGHT_KIND_SKILL, Origin: pb.SelfTaughtOrigin_SELF_TAUGHT_ORIGIN_USER_DIRECTED}, memory.ProposeIntent{RequireReview: true})
		return rec.GetId(), err
	}
}
