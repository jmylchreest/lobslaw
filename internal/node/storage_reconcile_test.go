package node

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hashicorp/raft"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/storage"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

type reconcileMount struct {
	label string
	path  string
	start func(context.Context) error
}

func (m *reconcileMount) Label() string                   { return m.label }
func (m *reconcileMount) Backend() string                 { return "blocked" }
func (m *reconcileMount) Path() string                    { return m.path }
func (m *reconcileMount) Healthy() bool                   { return true }
func (m *reconcileMount) Start(ctx context.Context) error { return m.start(ctx) }
func (m *reconcileMount) Stop(context.Context) error      { return nil }

func TestStorageReconcilerDoesNotBlockApply(t *testing.T) {
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	store, err := memory.OpenStore(filepath.Join(t.TempDir(), "state.db"), key)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	synctest.Test(t, func(t *testing.T) {
		n := &Node{
			store:  store,
			fsm:    memory.NewFSM(store),
			raft:   &memory.RaftNode{},
			server: grpc.NewServer(),
			log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		}
		if err := n.wireStorageStage(); err != nil {
			t.Fatal(err)
		}
		starts := make(chan string, 4)
		finished := make(chan error, 2)
		svc, err := storage.NewService(storage.ServiceConfig{
			Raft: n.raft, Store: store, Manager: n.storageMgr, Logger: n.log,
			Factories: map[string]storage.BackendFactory{
				"blocked": func(cfg *lobslawv1.StorageMount) (storage.Mount, error) {
					return &reconcileMount{label: cfg.Label, path: cfg.Path, start: func(ctx context.Context) error {
						starts <- cfg.Path
						if cfg.Path == "/slow" {
							<-ctx.Done()
							finished <- ctx.Err()
							return ctx.Err()
						}
						return nil
					}}, nil
				},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		n.storageSvc = svc
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan struct{})
		go func() {
			defer close(done)
			n.runStorageReconciler(ctx)
		}()
		put := func(path string) {
			t.Helper()
			data, err := proto.Marshal(&lobslawv1.LogEntry{
				Op: lobslawv1.LogOp_LOG_OP_PUT, Id: "shared",
				Payload: &lobslawv1.LogEntry_StorageMount{
					StorageMount: &lobslawv1.StorageMount{Label: "shared", Type: "blocked", Path: path},
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			applied := make(chan struct{})
			go func() {
				defer close(applied)
				if err, ok := n.fsm.Apply(&raft.Log{Data: data}).(error); ok {
					t.Errorf("apply: %v", err)
				}
			}()
			synctest.Wait()
			select {
			case <-applied:
			default:
				t.Fatal("mount operation blocked FSM apply")
			}
		}
		assertStart := func(want string) {
			t.Helper()
			select {
			case got := <-starts:
				if got != want {
					t.Fatalf("started %q, want %q", got, want)
				}
			default:
				t.Fatalf("mount %q was not started", want)
			}
		}
		put("/slow")
		assertStart("/slow")
		put("/intermediate")
		put("/latest")
		time.Sleep(storageReconcileTimeout)
		synctest.Wait()
		if err := <-finished; !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("mount error = %v, want deadline exceeded", err)
		}
		assertStart("/latest")
		put("/slow")
		assertStart("/slow")
		cancel()
		<-done
		if err := <-finished; !errors.Is(err, context.Canceled) {
			t.Fatalf("mount error = %v, want cancelled", err)
		}
	})
}
