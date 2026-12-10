package memory

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/dataformat"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestProfileMemoryContractGate(t *testing.T) {
	t.Parallel()
	for _, entry := range []*pb.LogEntry{
		{Op: pb.LogOp_LOG_OP_PUT, Id: "s", Payload: &pb.LogEntry_ProfileReviewUpdate{ProfileReviewUpdate: &pb.ProfileReviewUpdate{SessionId: "s"}}},
		{Op: pb.LogOp_LOG_OP_PUT, Id: "s", Payload: &pb.LogEntry_SessionAppend{SessionAppend: &pb.SessionAppendRecord{ProfileResumeTurn: "turn"}}},
		{Op: pb.LogOp_LOG_OP_CLAIM, Id: "profile:alice", Payload: &pb.LogEntry_Pinned{Pinned: &pb.PinnedMemory{ProfileMemory: &pb.ProfileMemoryState{Enabled: true}}}},
	} {
		if err := validateContractEntry(entry, dataformat.ContractState{Active: 10}); err == nil {
			t.Fatalf("contract 10 accepted %T", entry.Payload)
		}
		if err := validateContractEntry(entry, dataformat.ContractState{Active: 11}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestProfileReviewUsesCompletedDurableTurnsAndFinishesOnce(t *testing.T) {
	t.Parallel()
	sessions, pinned, review := profileTestStores(t, PinnedConfig{})
	ctx := t.Context()
	ref := SessionRef{Channel: "telegram", ChannelID: "123", UserID: "alice"}

	if err := pinned.SetProfileMemory(ctx, ref.UserID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := sessions.Append(ctx, ref, "before-consent", []TranscriptMessage{userMsg("I prefer American spelling.")}); err != nil {
		t.Fatal(err)
	}
	gen := profileTestGet(t, pinned, ref.UserID).GetProfileMemory().GetGeneration()
	const concise = "I prefer concise replies."
	for i := 1; i <= ProfileReviewInterval; i++ {
		text := "Hello there."
		if i == 1 {
			text = concise
		}
		profileTestAppend(t, sessions, ref, gen, i, text, i != ProfileReviewInterval, false)
	}
	profileTestAppend(t, sessions, ref, gen, 2, "Duplicate delivery", true, false)
	if _, err := review.Next(ctx); !errors.Is(err, types.ErrNotFound) {
		t.Fatalf("a duplicate or paused turn counted early: %v", err)
	}
	turnID := fmt.Sprintf("tg-%d", ProfileReviewInterval)
	resume := ProfileTurn{Resume: true, Complete: true}
	for range 2 {
		if _, err := sessions.AppendProfileTurn(ctx, ref, turnID, []TranscriptMessage{assistantMsg("Done")}, false, resume); err != nil {
			t.Fatal(err)
		}
	}
	// Fresh service instances use the same durable review window.
	review = NewProfileReviewStore(sessions.raft, pinned)
	window, claim, profile, evidence := profileTestClaim(t, review)
	if len(evidence) != 1 || evidence[window.Ready[0].Seq] != concise {
		t.Fatalf("wrong evidence selected: %v", evidence)
	}
	facts := []*pb.ProfileReviewFact{{Field: "response_length", Value: "concise", SourceSeq: window.Ready[0].Seq}}
	if err := review.Finish(ctx, window, claim, profile.Revision, facts); err != nil {
		t.Fatal(err)
	}
	if err := review.Finish(ctx, window, claim, profile.Revision, facts); !errors.Is(err, ErrClaimConflict) {
		t.Fatalf("duplicate finish: %v", err)
	}
	got := profileTestGet(t, pinned, ref.UserID)
	if got.GetProfileMemory().GetLearned()["response_length"] != "concise" || len(got.Entries) != 0 {
		t.Fatalf("incorrect pinned profile: %v", got)
	}
	if err := pinned.ForgetLearned(ctx, ref.UserID, "response_length"); err != nil {
		t.Fatal(err)
	}
	if got := profileTestGet(t, pinned, ref.UserID); len(got.GetProfileMemory().GetLearned()) != 0 || got.GetProfileMemory().GetGeneration() == gen {
		t.Fatalf("forget failed to fence old sources: %v", got)
	}
	if _, err := review.Next(ctx); !errors.Is(err, types.ErrNotFound) {
		t.Fatalf("old evidence remained eligible: %v", err)
	}
}

func TestProfileReviewCommitFences(t *testing.T) {
	t.Parallel()
	for _, action := range []string{"edit", "delete", "opt-out", "manual-edit", "capacity", "invented-value"} {
		t.Run(action, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			cfg := PinnedConfig{}
			if action == "capacity" {
				cfg.ProfileCap = 8
			}
			sessions, pinned, review := profileTestStores(t, cfg)
			ref := SessionRef{Channel: "telegram", ChannelID: "123", UserID: "alice"}
			if err := pinned.SetProfileMemory(ctx, ref.UserID, true); err != nil {
				t.Fatal(err)
			}
			gen := profileTestGet(t, pinned, ref.UserID).GetProfileMemory().GetGeneration()
			for i := 1; i <= ProfileReviewInterval; i++ {
				profileTestAppend(t, sessions, ref, gen, i, "I prefer metric units.", true, false)
			}
			w, claim, profile, _ := profileTestClaim(t, review)
			expected := error(nil)
			value := "metric"
			switch action {
			case "edit":
				profileTestAppend(t, sessions, ref, gen, 1, "I prefer imperial units.", true, true)
			case "delete":
				if err := sessions.Forget(ctx, ref); err != nil {
					t.Fatal(err)
				}
				expected = ErrClaimConflict
			case "opt-out":
				if err := pinned.SetProfileMemory(ctx, ref.UserID, false); err != nil {
					t.Fatal(err)
				}
				expected = ErrClaimConflict
			case "manual-edit":
				if err := pinned.Add(ctx, PinnedProfile, ref.UserID, "Prefers imperial units"); err != nil {
					t.Fatal(err)
				}
				expected = ErrClaimConflict
			case "invented-value":
				value = "imperial"
			}
			facts := []*pb.ProfileReviewFact{{Field: "units", Value: value, SourceSeq: w.Ready[0].Seq}}
			if err := review.Finish(ctx, w, claim, profile.Revision, facts); !errors.Is(err, expected) {
				t.Fatalf("finish error = %v, want %v", err, expected)
			}
			if got := profileTestGet(t, pinned, ref.UserID); len(got.GetProfileMemory().GetLearned()) != 0 {
				t.Fatalf("invalid write changed the profile: %v", got)
			}
		})
	}
}

func TestProfileReviewPortableConsent(t *testing.T) {
	t.Parallel()
	profile := &pb.PinnedMemory{ProfileMemory: &pb.ProfileMemoryState{
		Enabled: true, Generation: "private", EvidenceAfterUnix: 100,
		Learned: map[string]string{"units": "metric"},
	}}
	portable := proto.CloneOf(profile)
	if err := portableMessage(portable.ProtoReflect()); err != nil {
		t.Fatal(err)
	}
	if got := portable.GetProfileMemory(); got.GetEnabled() || got.GetGeneration() != "" || got.GetEvidenceAfterUnix() != 0 || got.GetLearned()["units"] != "metric" {
		t.Fatalf("unexpected portable profile: %v", got)
	}
	raw, err := proto.Marshal(portable)
	if err != nil {
		t.Fatal(err)
	}
	entry := &pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Payload: &pb.LogEntry_ArchiveBatch{ArchiveBatch: &pb.ArchiveBatch{
		Records: []*pb.ArchiveMutation{{Kind: "pinned", Payload: raw}},
	}}}
	if err := validateContractEntry(entry, dataformat.ContractState{Active: contractProfileMemory - 1}); err == nil {
		t.Fatal("learned profile imported before contract activation")
	}
	if err := validateContractEntry(entry, dataformat.ContractState{Active: contractProfileMemory}); err != nil {
		t.Fatal(err)
	}
	profile.ProfileMemory.Learned = nil
	if err := portableMessage(profile.ProtoReflect()); err != nil {
		t.Fatal(err)
	}
	if profile.ProfileMemory != nil {
		t.Fatal("consent-only profile left a contract-11 field in the archive")
	}
}

func profileTestStores(t *testing.T, cfg PinnedConfig) (*SessionService, *PinnedStore, *ProfileReviewStore) {
	t.Helper()
	svc := newTestServiceStack(t)
	activateProvenanceContract(t, svc, contractProfileMemory)
	pinned, err := NewPinnedStore(svc.raft, svc.store, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return NewSessionService(svc.raft, svc.store, SessionConfig{}), pinned, NewProfileReviewStore(svc.raft, pinned)
}

func profileTestAppend(t *testing.T, sessions *SessionService, ref SessionRef, gen string, order int, text string, complete, edit bool) {
	t.Helper()
	_, err := sessions.AppendProfileTurn(t.Context(), ref, fmt.Sprintf("tg-%d", order),
		[]TranscriptMessage{userMsg(text), assistantMsg("Okay.")}, edit,
		ProfileTurn{Generation: gen, Text: text, Scope: "owner", Order: uint64(order), EventUnix: time.Now().Unix() + 1, Complete: complete})
	if err != nil {
		t.Fatal(err)
	}
}

func profileTestGet(t *testing.T, pinned *PinnedStore, user string) *pb.PinnedMemory {
	t.Helper()
	profile, err := pinned.Get(PinnedProfile, user)
	if err != nil {
		t.Fatal(err)
	}
	return profile
}

func profileTestClaim(t *testing.T, review *ProfileReviewStore) (*pb.ProfileReviewWindow, string, *pb.PinnedMemory, map[uint64]string) {
	t.Helper()
	w, err := review.Next(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	claim, err := review.Claim(t.Context(), w)
	if err != nil {
		t.Fatal(err)
	}
	profile, evidence, err := review.Read(w, claim)
	if err != nil {
		t.Fatal(err)
	}
	return w, claim, profile, evidence
}
