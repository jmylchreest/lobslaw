package node

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"sync/atomic"
	"testing"

	"google.golang.org/grpc"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/lifecycle"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/config"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestShutdownWaitsForBackgroundWork(t *testing.T) {
	t.Parallel()
	n := &Node{server: grpc.NewServer(), shutdownOnce: make(chan struct{}), log: slog.Default(), background: lifecycle.NewGroup(slog.Default())}
	started := make(chan struct{})
	var finished atomic.Bool
	n.background.Go(context.Background(), func(ctx context.Context) {
		close(started)
		<-ctx.Done()
		finished.Store(true)
	})
	<-started

	if err := n.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !finished.Load() {
		t.Fatal("Shutdown returned while background work was still running")
	}
	if n.background.Go(context.Background(), func(context.Context) { t.Error("work ran after Shutdown") }) {
		t.Fatal("background work was accepted after Shutdown")
	}
}

type panicProvider struct{}

func (panicProvider) Chat(context.Context, compute.ChatRequest) (*compute.ChatResponse, error) {
	panic("provider bug")
}

// A panicking inbox task fails its item and returns, rather than killing the drain.
func TestInboxDrainFailsPanickingItem(t *testing.T) {
	dir := t.TempDir()
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{NodeID: "tasks", Functions: []types.NodeFunction{types.FunctionMemory, types.FunctionPolicy, types.FunctionStorage}, ListenAddr: "127.0.0.1:0", DataDir: filepath.Join(dir, "data"), Bootstrap: true, SnapshotTarget: "storage:test", Creds: soulTestCreds(t, dir, "tasks"), MemoryKey: key, Users: []config.UserConfig{{ID: "alice"}}}
	calls, forbidden := 0, 0
	n, _ := bootTeamTaskNode(t, cfg, panicProvider{}, &calls, &forbidden)
	ctx := t.Context()
	if _, err := n.botSvc.Put(ctx, &pb.BotRecord{Id: "worker", Owner: "user:alice", Enabled: true}, 0); err != nil {
		t.Fatal(err)
	}
	item, err := n.inboxSvc.Post(ctx, &pb.BotInboxItem{Recipient: "worker", RequestedBy: "user:alice", TaskClaims: turn.ClaimsToProto(&types.Claims{UserID: "alice", Scope: "limited"}), Body: "do it"})
	if err != nil {
		t.Fatal(err)
	}

	if err := n.drainOneInboxItem(ctx, "worker"); !errors.Is(err, lifecycle.ErrPanic) {
		t.Fatalf("drain = %v, want the panic reported as an error", err)
	}
	got, err := n.inboxSvc.Get(ctx, "worker", item.Id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != pb.InboxStatus_INBOX_STATUS_FAILED {
		t.Fatalf("panicking item left in %s, want FAILED", got.Status)
	}
}

// A panic in one bot's drain must not starve the bots after it.
func TestDrainEachContainsPanicPerRecipient(t *testing.T) {
	t.Parallel()
	var drained []string
	drainEach(t.Context(), slog.New(slog.DiscardHandler), []string{"poison", "next"}, func(_ context.Context, recipient string) error {
		if recipient == "poison" {
			panic("drain bug")
		}
		drained = append(drained, recipient)
		return nil
	})
	if len(drained) != 1 || drained[0] != "next" {
		t.Fatalf("drained %v after a panicking recipient, want [next]", drained)
	}
}
