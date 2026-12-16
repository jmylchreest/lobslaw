package scheduler

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// A leader whose binary lacks a handler must leave the task alone, writing nothing, so a node that has it can run it later.
func TestTaskWithoutALocalHandlerCostsNoRaftEntriesAndRunsOnceHandled(t *testing.T) {
	node, _ := singleNodeRaft(t, "n1")
	var logs syncBuffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	cfg := Config{NodeID: "node-a", MaxSleep: 50 * time.Millisecond, MinFireInterval: 20 * time.Millisecond, Logger: log}
	bare, err := NewScheduler(cfg, node, NewHandlerRegistry())
	if err != nil {
		t.Fatal(err)
	}
	seedTask(t, node, &lobslawv1.ScheduledTaskRecord{Id: "review-discovery-rr-x", Owner: "bot:flint", Schedule: "@every 15m", HandlerRef: "github:review-discovery", Enabled: true,
		NextRun: timestamppb.New(time.Now().Add(-time.Second)), Params: map[string]string{"requested_by": "user:alice"}})
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() { _ = bare.Run(ctx); close(done) }()
	// DECISION: the first half second absorbs the one post-election barrier entry, which is not scheduling churn.
	time.Sleep(500 * time.Millisecond)
	before := node.AppliedIndex()
	<-done
	if got := bare.fireAttempts.Load(); got < 5 {
		t.Fatalf("only %d scheduler passes ran, so the test proved nothing", got)
	}
	if got := node.AppliedIndex() - before; got != 0 {
		t.Fatalf("a task with no local handler cost %d raft entries", got)
	}
	if n := strings.Count(logs.String(), "has no handler for it"); n != 1 {
		t.Fatalf("expected one rate-limited log line, got %d:\n%s", n, logs.String())
	}

	var fired atomic.Int32
	reg := NewHandlerRegistry()
	if err := reg.RegisterTask("github:review-discovery", func(context.Context, *lobslawv1.ScheduledTaskRecord) error {
		fired.Add(1)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	upgraded, err := NewScheduler(cfg, node, reg)
	if err != nil {
		t.Fatal(err)
	}
	ctx2, cancel2 := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel2()
	go func() { _ = upgraded.Run(ctx2) }()
	deadline := time.After(4 * time.Second)
	for fired.Load() == 0 {
		select {
		case <-deadline:
			t.Fatal("the task was not picked up once a node with the handler led")
		case <-time.After(20 * time.Millisecond):
		}
	}
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
