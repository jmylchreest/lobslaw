package node

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/hearth"
	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/config"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestHearthUsesDurableTeamExecution(t *testing.T) {
	dir := t.TempDir()
	key, e := crypto.GenerateKey()
	if e != nil {
		t.Fatal(e)
	}
	cfg := Config{NodeID: "hearth-fixture", Functions: []types.NodeFunction{types.FunctionMemory, types.FunctionStorage}, ListenAddr: "127.0.0.1:0", DataDir: filepath.Join(dir, "data"), Bootstrap: true, SnapshotTarget: "storage:test", Creds: soulTestCreds(t, dir, "hearth-fixture"), MemoryKey: key, Users: []config.UserConfig{{ID: "alice"}}}
	cfg.SelfLearningMode = "auto"
	var calls, forbidden int
	n, _ := bootTeamTaskNode(t, cfg, compute.NewMockProvider(compute.MockResponse{Content: "A real team inbox result"}), &calls, &forbidden, func(n *Node, _ *compute.AgentConfig) {
		n.cfg.Functions = append(n.cfg.Functions, types.FunctionComputeTeams)
	})
	ctx := t.Context()
	if _, e = n.botSvc.Put(ctx, &pb.BotRecord{Id: "worker", Owner: "user:alice", Enabled: true}, 0); e != nil {
		t.Fatal(e)
	}
	h, e := n.openHearth(n.taskApprovalAPI())
	if e != nil {
		t.Fatal(e)
	}
	post := func(owner string) *httptest.ResponseRecorder {
		res := httptest.NewRecorder()
		h.Serve(res, httptest.NewRequest("POST", "/v1/hearth/jobs", bytes.NewBufferString(`{"request":"retry-key","title":"Compile notes","outcome":"Write something useful","bot":"worker","formats":["pdf","csv"]}`)), owner)
		return res
	}
	if res := post("user:bob"); res.Code == 200 {
		t.Fatal("unowned bot accepted work")
	}
	res := post("user:alice")
	if res.Code != 200 {
		t.Fatalf("submit: %s", res.Body.String())
	}
	res = post("user:alice")
	if res.Code != 200 {
		t.Fatalf("idempotent retry: %s", res.Body.String())
	}
	for deadline := time.Now().Add(7 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		h.Tick(ctx)
		_ = n.drainOneInboxItem(ctx, "worker")
		r := httptest.NewRecorder()
		h.Serve(r, httptest.NewRequest("GET", "/v1/hearth", nil), "user:alice")
		var snap hearth.Snapshot
		if e = json.Unmarshal(r.Body.Bytes(), &snap); e != nil {
			t.Fatal(e)
		}
		if len(snap.Artifacts) == 1 {
			if len(snap.Jobs) != 1 || len(snap.Deliveries) != 1 || snap.Artifacts[0].Versions[0].Text != "A real team inbox result" {
				t.Fatalf("wrong result: %+v", snap)
			}
			assertHearthRestoresFromRaftSnapshot(t, n, key)
			assertHearthSkillDraft(t, n, h, snap.Jobs[0].ID)
			return
		}
	}
	t.Fatal("the queued team task never reached Hearth")
}

func assertHearthSkillDraft(t *testing.T, n *Node, h *hearth.Service, jobID string) {
	t.Helper()
	ctx := t.Context()
	newSkill := func(name, owner, body string) *pb.SelfTaughtRecord {
		return &pb.SelfTaughtRecord{Kind: pb.SelfTaughtKind_SELF_TAUGHT_KIND_SKILL, Name: name, Owner: owner, Body: body}
	}
	if _, err := n.selfTaught.Propose(ctx, newSkill("private-check", "bot:other", "Original procedure"), memory.ProposeIntent{}); err != nil {
		t.Fatal(err)
	}
	post := func(name, steps string) *httptest.ResponseRecorder {
		payload, err := json.Marshal(map[string]string{"name": name, "steps": steps})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		h.Serve(w, httptest.NewRequest("POST", "/v1/hearth/teach-skill/"+jobID, bytes.NewReader(payload)), "user:alice")
		return w
	}
	if w := post("private-check", "Another owner's replacement"); w.Code < 400 {
		t.Fatalf("cross-owner collision accepted: %s", w.Body)
	}
	if got, err := n.selfTaught.Get("skill:private-check"); err != nil || got.GetOwner() != "bot:other" || got.GetBody() != "Original procedure" || got.Pending != nil {
		t.Fatalf("foreign skill changed: %v, %v", got, err)
	}
	w := post("recheck-notes", "Compare the notes and link each source.")
	var saved struct{ ID, ReviewPath string }
	if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil || w.Code != 200 || saved.ReviewPath != "/learned" {
		t.Fatalf("draft response: %d %s", w.Code, w.Body)
	}
	got, err := n.selfTaught.Get(saved.ID)
	if err != nil || got.GetOwner() != "bot:worker" || got.GetOrigin() != pb.SelfTaughtOrigin_SELF_TAUGHT_ORIGIN_USER_DIRECTED || got.GetState() != pb.SelfTaughtState_SELF_TAUGHT_STATE_PROPOSED {
		t.Fatalf("wrong draft owner, origin or state: %v, %v", got, err)
	}
	if _, err := n.selfTaught.Approve(ctx, saved.ID, "user:alice"); err != nil {
		t.Fatal(err)
	}
	if w := post("recheck-notes", "Review the newest notes before drafting."); w.Code != 200 {
		t.Fatalf("refinement: %d %s", w.Code, w.Body)
	}
	got, err = n.selfTaught.Get(saved.ID)
	if err != nil || got.GetBody() != "Compare the notes and link each source." || got.GetPending().GetBody() != "Review the newest notes before drafting." {
		t.Fatalf("auto mode activated a draft refinement: %v, %v", got, err)
	}
}

func assertHearthRestoresFromRaftSnapshot(t *testing.T, n *Node, key crypto.Key) {
	t.Helper()
	var backup bytes.Buffer
	if err := n.store.WriteSnapshot(&backup); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	store, err := memory.OpenStore(filepath.Join(dir, "restored.db"), key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.RestoreFromSnapshot(&backup); err != nil {
		t.Fatal(err)
	}
	restored, err := hearth.OpenReplicated(dir, hearth.Options{}, hearthStore{store: store, key: key})
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	restored.Serve(w, httptest.NewRequest("GET", "/v1/hearth", nil), "user:alice")
	var snap hearth.Snapshot
	if err := json.Unmarshal(w.Body.Bytes(), &snap); err != nil || len(snap.Jobs) != 1 || len(snap.Artifacts) != 1 || len(snap.Deliveries) != 1 || snap.Artifacts[0].Versions[0].Text != "A real team inbox result" {
		t.Fatalf("snapshot lost workspace state: %s, %v", w.Body, err)
	}
}

func TestHearthRemindersAndPeerMessages(t *testing.T) {
	dir := t.TempDir()
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{NodeID: "hearth-notes", Functions: []types.NodeFunction{types.FunctionMemory, types.FunctionStorage}, ListenAddr: "127.0.0.1:0", DataDir: filepath.Join(dir, "data"), Bootstrap: true, SnapshotTarget: "storage:test", Creds: soulTestCreds(t, dir, "hearth-notes"), MemoryKey: key, Users: []config.UserConfig{{ID: "alice"}}}
	var calls, forbidden int
	n, _ := bootTeamTaskNode(t, cfg, compute.NewMockProvider(), &calls, &forbidden, func(n *Node, _ *compute.AgentConfig) {
		n.cfg.Functions = append(n.cfg.Functions, types.FunctionComputeTeams)
	})
	ctx := t.Context()
	for _, bot := range []*pb.BotRecord{
		{Id: "fern", DisplayName: "Fern", Owner: "user:alice", Enabled: true, GroupId: "workshop"},
		{Id: "pip", DisplayName: "Pip", Owner: "user:alice", Enabled: true, GroupId: "workshop"},
		{Id: "other", Owner: "user:alice", Enabled: true, GroupId: "other-workshop"},
	} {
		if _, err := n.botSvc.Put(ctx, bot, 0); err != nil {
			t.Fatal(err)
		}
	}
	n.hearth, err = n.openHearth(n.taskApprovalAPI())
	if err != nil {
		t.Fatal(err)
	}
	if err := n.registerHearthDelivery(n.hearth); err != nil {
		t.Fatal(err)
	}
	claims := &types.Claims{UserID: "alice"}
	theTurn := turn.WithIdentity(ctx, turn.Identity{BotID: "fern", Principal: identity.Bot("fern"), BotOwner: identity.User("alice"), UserID: "alice", OriginalClaims: claims})
	peer, _ := n.builtinsRegistry.Get(hearthPeerTool)
	if _, _, err := peer(theTurn, map[string]string{"bot_id": "other", "text": "outside team"}); err == nil {
		t.Fatal("delivered outside the team")
	}
	if _, _, err := peer(theTurn, map[string]string{"bot_id": "pip", "text": "Here are the findings."}); err != nil {
		t.Fatal(err)
	}
	items, err := n.inboxSvc.Recent(ctx, "pip", 10)
	if err != nil || len(items) != 1 || items[0].GetSender() != "bot:fern" || items[0].GetStatus() != "done" || items[0].GetResult() != "Here are the findings." {
		t.Fatalf("expected one received note: %v, %v", items, err)
	}
	c := &pb.AgentCommitment{Id: "check-reminder", Owner: "bot:fern", CreatedFor: "alice", Params: map[string]string{"channel": "bot", "chat_id": "fern", "reminder": "Time to do a jumping star."}}
	for range 2 {
		if err := n.runCommitmentAsAgentTurn(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	w := httptest.NewRecorder()
	n.hearth.Serve(w, httptest.NewRequest("GET", "/v1/hearth", nil), "user:alice")
	var snapshot hearth.Snapshot
	if err := json.Unmarshal(w.Body.Bytes(), &snapshot); err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Deliveries) != 1 || snapshot.Deliveries[0].Bot != "fern" || snapshot.Deliveries[0].Kind != "reminder" || snapshot.Deliveries[0].Read || snapshot.Deliveries[0].Text != "Time to do a jumping star." {
		t.Fatalf("unexpected reminder: %+v", snapshot.Deliveries)
	}
}
