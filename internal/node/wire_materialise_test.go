package node

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"

	"google.golang.org/grpc"

	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/skills"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestShutdownJoinsRaftSkillMaterialisation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := crossOwnerTestStore(t)
		fsm := memory.NewFSM(store)
		selfTaught, err := memory.NewSelfTaughtStore(reviewApplier{fsm}, store, memory.SelfLearningAuto)
		if err != nil {
			t.Fatal(err)
		}
		n := &Node{
			cfg:           Config{DataDir: t.TempDir()},
			fsm:           fsm,
			log:           slog.Default(),
			selfTaught:    selfTaught,
			server:        grpc.NewServer(),
			shutdownOnce:  make(chan struct{}),
			skillRegistry: skills.NewRegistry(slog.Default()),
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		if err := n.startMaterialiser(ctx); err != nil {
			t.Fatal(err)
		}

		writing := make(chan struct{})
		release := make(chan struct{})
		releaseWrite := sync.OnceFunc(func() { close(release) })
		defer releaseWrite()
		n.beforeMaterialise = sync.OnceFunc(func() {
			close(writing)
			<-release
		})

		applySkill := func(name string) {
			t.Helper()
			if _, err := selfTaught.Propose(ctx, &lobslawv1.SelfTaughtRecord{
				Kind:  lobslawv1.SelfTaughtKind_SELF_TAUGHT_KIND_SKILL,
				Name:  name,
				Owner: "user:alice",
				Body:  "Example procedure",
			}, memory.ProposeIntent{Distinct: true}); err != nil {
				t.Fatal(err)
			}
		}
		applySkill("in-flight")
		synctest.Wait()
		select {
		case <-writing:
		default:
			t.Fatal("the FSM apply did not start a materialiser pass")
		}
		applySkill("queued")

		stopped := make(chan struct{})
		var shutdownErr error
		go func() {
			shutdownErr = n.Shutdown(context.Background())
			close(stopped)
		}()
		<-n.shutdownOnce
		synctest.Wait()
		select {
		case <-stopped:
			t.Fatal("Shutdown returned while the Raft-triggered cache write was blocked")
		default:
		}

		releaseWrite()
		<-stopped
		if shutdownErr != nil {
			t.Fatal(shutdownErr)
		}
		root := n.materialiser.AgentRoot()
		if _, err := os.Stat(filepath.Join(root, "in-flight", "0.0.1", skills.BodyFile)); err != nil {
			t.Fatalf("Shutdown returned without the cache write installed: %v", err)
		}
		applySkill("after-shutdown")
		// The store is kept open to exercise a late synchronous approval
		// even after the node and the cache worker have stopped.
		if err := n.materialiseOnce(); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		for _, name := range []string{"queued", "after-shutdown"} {
			if _, err := os.Stat(filepath.Join(root, name)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("cache entry %q after shutdown: stat error = %v, want no entry", name, err)
			}
		}
	})
}

// The callback runs inside FSM.Apply, under the FSM's own lock. If it
// ever blocked, a full wake channel would stall raft itself.
func TestNotifyMaterialiseNeverBlocks(t *testing.T) {
	t.Parallel()
	n := &Node{materialiseWake: make(chan struct{}, 1)}

	// Far more sends than the buffer holds. Any blocking send here
	// deadlocks the test rather than failing it, which is the point:
	// this is the property that would take the cluster down.
	for range 100 {
		n.notifyMaterialise()
	}

	if got := len(n.materialiseWake); got != 1 {
		t.Errorf("wake channel holds %d requests; a burst of applies must collapse to one pass", got)
	}
}

// A queued wake is not lost: the pass that answers it reads the store
// when it runs, so it sees everything that arrived while it was queued.
func TestMaterialiseWakeIsCoalescedNotDropped(t *testing.T) {
	t.Parallel()
	n := &Node{materialiseWake: make(chan struct{}, 1)}

	n.notifyMaterialise()
	<-n.materialiseWake // a pass starts

	// More changes land while it runs.
	n.notifyMaterialise()
	select {
	case <-n.materialiseWake:
	default:
		t.Error("a change arriving during a pass was dropped; it would wait for the backstop tick")
	}
}
