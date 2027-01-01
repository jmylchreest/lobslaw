package tools

import (
	"testing"

	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/turn"
)

func TestCommitmentRefusesExposedDeferredWork(t *testing.T) {
	for _, tc := range []struct {
		name, field string
		exposed     bool
		refused     bool
	}{
		{name: "exposed prompt", field: "prompt", exposed: true, refused: true},
		{name: "exposed reminder", field: "reminder", exposed: true},
		{name: "unexposed prompt", field: "prompt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := turn.WithProvenance(t.Context(), turn.ProvenanceClean)
			turn.IncludeExposure(ctx, tc.exposed, "fetch_url")
			ctx = turn.WithIdentity(ctx, turn.Identity{Principal: identity.Bot("fern"), BotID: "fern", BotOwner: identity.User("alice"), UserID: "alice", Channel: "bot", ChannelID: "fern"})
			var raft fakeApplier
			_, code, err := newCommitmentCreateHandler(&raft, true)(ctx, map[string]string{"when": "2m", tc.field: "The page title was Example Domain."})
			if tc.refused {
				const message = "commitment_create: work cannot run unattended later after this conversation read outside content; if the reminder text is already known, call again with reminder; otherwise tell the user it can't be scheduled from this conversation"
				if code != 2 || err == nil || err.Error() != message || len(raft.entries) != 0 {
					t.Fatalf("expected actionable refusal without a proposal: code=%d err=%v entries=%d", code, err, len(raft.entries))
				}
				return
			}
			if code != 0 || err != nil || len(raft.entries) != 1 || raft.entries[0].GetCommitment().UntrustedExposure != tc.exposed {
				t.Fatalf("expected accepted commitment retaining exposure: code=%d err=%v entries=%v", code, err, raft.entries)
			}
		})
	}
}

func TestScheduleExposureDependsOnApprovalRoute(t *testing.T) {
	for _, tc := range []struct {
		name    string
		exposed bool
		bot     bool
	}{
		{name: "unexposed user"},
		{name: "exposed user", exposed: true},
		{name: "exposed bot has durable approvals", exposed: true, bot: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := turn.WithProvenance(t.Context(), turn.ProvenanceClean)
			turn.IncludeExposure(ctx, tc.exposed)
			id := turn.Identity{Principal: identity.User("alice"), UserID: "alice"}
			if tc.bot {
				id.Principal, id.BotID, id.BotOwner = identity.Bot("fern"), "fern", identity.User("alice")
			}
			ctx = turn.WithIdentity(ctx, id)
			var raft fakeApplier
			_, code, err := newScheduleCreateHandler(&raft)(ctx, map[string]string{"name": "Daily check", "when": "daily 09:00", "prompt": "Check the page"})
			if tc.exposed && !tc.bot {
				if code != 2 || err == nil || len(raft.entries) != 0 {
					t.Fatalf("expected refusal without proposal: code=%d err=%v entries=%v", code, err, raft.entries)
				}
			} else if code != 0 || err != nil || len(raft.entries) != 1 || raft.entries[0].GetScheduledTask().UntrustedExposure != tc.exposed {
				t.Fatalf("expected schedule retaining exposure: code=%d err=%v entries=%v", code, err, raft.entries)
			}
		})
	}
}
