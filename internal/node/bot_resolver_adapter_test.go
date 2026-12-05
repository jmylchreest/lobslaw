package node

import (
	"testing"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestBotProfileCarriesExposedActions(t *testing.T) {
	for _, mode := range []string{"approve", "deny", "off", "unknown"} {
		t.Run(mode, func(t *testing.T) {
			profile := botProfileFrom(&pb.BotRecord{Id: "research", Owner: "user:alice", ExposedActions: mode})
			if profile.ExposedActions != types.ExposedActions(mode) {
				t.Fatalf("setting dropped from resolved profile: %+v", profile)
			}
		})
	}
}
