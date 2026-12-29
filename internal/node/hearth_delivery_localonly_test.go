package node

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/hearth"
	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/memory/memorytest"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// TestHobDeliveryStampsLocalOnlyVersion checks that the post_hob_delivery tool
// carries the turn's local-only restriction onto the report version it stores,
// so a delivery made from a local-only turn cannot surface in chat.
func TestHobDeliveryStampsLocalOnlyVersion(t *testing.T) {
	n := bootHearthProgressNode(t, compute.NewMockProvider())
	memorytest.ActivateContracts(t, n.raft, memory.ContractHearthLocalOnly)
	tool, ok := n.builtinsRegistry.Get("post_hob_delivery")
	if !ok {
		t.Fatal("post_hob_delivery is not registered")
	}
	live := func(context.Context, *pb.CheckGrantTaskApprovalRequest) (*pb.CheckGrantTaskApprovalResponse, error) {
		return &pb.CheckGrantTaskApprovalResponse{}, nil
	}
	leg := func(turnID string) context.Context {
		return turn.WithIdentity(t.Context(), turn.Identity{BotID: "fern", Principal: identity.Bot("fern"), BotOwner: identity.User("alice"), UserID: "alice", OriginalClaims: &types.Claims{UserID: "alice"}, TurnID: turnID})
	}

	localCtx := compute.WithTaskExecution(turn.WithRestrictions(leg("local-turn"), &pb.WorkRestrictions{LocalOnly: true}), turn.TaskScope{ID: "task-local", Owner: "user:alice", Actor: "bot:fern", ClaimToken: "claim"}, live)
	payload, status, err := tool(localCtx, map[string]string{"title": "Local report", "text": "Private findings", "filename": "report.md", "file_base64": base64.StdEncoding.EncodeToString([]byte("Private findings"))})
	if status != 0 || err != nil {
		t.Fatalf("local delivery rejected: %d %v", status, err)
	}
	var local struct {
		DeliveryID string `json:"delivery_id"`
	}
	if err := json.Unmarshal(payload, &local); err != nil {
		t.Fatal(err)
	}
	inTask := compute.WithTaskExecution(leg("plain-turn"), turn.TaskScope{ID: "task-plain", Owner: "user:alice", Actor: "bot:fern", ClaimToken: "claim"}, live)
	if _, status, err := tool(inTask, map[string]string{"title": "Public report", "text": "Shared findings", "filename": "report.md", "file_base64": base64.StdEncoding.EncodeToString([]byte("Shared findings"))}); status != 0 || err != nil {
		t.Fatalf("plain delivery rejected: %d %v", status, err)
	}

	w := httptest.NewRecorder()
	n.hearth.Serve(w, httptest.NewRequest(http.MethodGet, "/v1/hearth", nil), "user:alice")
	if w.Code != http.StatusOK {
		t.Fatalf("snapshot: %d", w.Code)
	}
	var snap hearth.Snapshot
	if err := json.Unmarshal(w.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	var localVersion, plainVersion *hearth.Version
	for i := range snap.Artifacts {
		a := snap.Artifacts[i]
		if len(a.Versions) == 0 {
			continue
		}
		if a.Title == "Local report" {
			localVersion = &a.Versions[0]
		}
		if a.Title == "Public report" {
			plainVersion = &a.Versions[0]
		}
	}
	if localVersion == nil || !localVersion.LocalOnly {
		t.Fatalf("local-only delivery did not stamp its version local-only: %+v", localVersion)
	}
	if plainVersion == nil || plainVersion.LocalOnly {
		t.Fatalf("plain delivery version stamped local-only: %+v", plainVersion)
	}
}
