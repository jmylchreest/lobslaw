package gateway

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

func TestContinuationsQueueUnderEveryMode(t *testing.T) {
	for _, mode := range []QueueMode{QueueSerial, QueueLatest, QueueDebounce, QueueOff, QueueSmart} {
		t.Run(string(mode), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				g := NewTurnGate(mode, time.Second, discardLogger())
				first, d := g.acquire(context.Background(), "chat", "active", "active", true)
				if d != Admitted {
					t.Fatal(d)
				}
				order := make([]string, 0)
				start := func(id string, continuation bool) {
					go func() {
						var l *Lease
						var d Disposition
						if continuation {
							l, d = g.acquireContinuation(context.Background(), "chat", id)
						} else {
							l, d = g.Acquire(context.Background(), "chat", id, id)
						}
						if continuation && d != Admitted {
							t.Errorf("continuation %s got %v", id, d)
						}
						if d == Admitted {
							order = append(order, id)
							if len(l.Batch) > 1 {
								t.Errorf("folded batch: %v", l.Batch)
							}
							l.Release()
						}
					}()
					synctest.Wait()
				}
				start("before", false)
				start("resume-1", true)
				start("between", false)
				start("resume-2", true)
				start("after", false)
				if len(order) != 0 {
					t.Fatalf("work overlapped active turn: %v", order)
				}
				first.Release()
				synctest.Wait()
				want := []string{"before", "resume-1", "between", "resume-2", "after"}
				switch mode {
				case QueueOff:
					want = []string{"resume-1", "resume-2"}
				case QueueLatest:
					want = []string{"resume-1", "resume-2", "after"}
				}
				if !slices.Equal(order, want) {
					t.Fatalf("execution order %v, want %v", order, want)
				}
			})
		})
	}
}

func TestContinuationIsNotAbsorbedByFoldWindow(t *testing.T) {
	for _, mode := range []QueueMode{QueueDebounce, QueueSmart} {
		t.Run(string(mode), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				g := NewTurnGate(mode, time.Second, discardLogger())
				admitted := make(chan *Lease)
				go func() {
					l, d := g.Acquire(context.Background(), "chat", "text", "text")
					if d != Admitted {
						t.Errorf("text got %v", d)
					}
					admitted <- l
				}()
				synctest.Wait()
				resumed := false
				go func() {
					l, d := g.acquireContinuation(context.Background(), "chat", "resume")
					if d != Admitted {
						t.Errorf("continuation got %v", d)
					}
					resumed = true
					l.Release()
				}()
				l := <-admitted
				synctest.Wait()
				if resumed || !slices.Equal(l.Batch, []string{"text"}) {
					t.Fatal("continuation joined the text turn")
				}
				l.Release()
				synctest.Wait()
				if !resumed {
					t.Fatal("continuation never ran")
				}
			})
		})
	}
}

func TestContinuationWaitsForClusterLease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		leaser := &fakeLeaser{}
		leaser.hold("chat")
		g := NewTurnGate(QueueOff, 0, discardLogger()).WithLeaser(leaser, time.Hour)
		admitted := make(chan *Lease)
		go func() {
			l, d := g.acquireContinuation(context.Background(), "chat", "resume")
			if d != Admitted {
				t.Errorf("continuation got %v", d)
			}
			admitted <- l
		}()
		synctest.Wait()
		if len(leaser.handles) != 0 {
			t.Fatal("acquired a cluster lease held elsewhere")
		}
		leaser.mu.Lock()
		delete(leaser.held, "chat")
		leaser.mu.Unlock()
		l := <-admitted
		keys, turns, handles := leaser.stats()
		if !slices.Equal(keys, []string{"chat"}) || !slices.Equal(turns, []string{"resume"}) {
			t.Fatalf("lease identity: %v %v", keys, turns)
		}
		l.Release()
		if !handles[0].released.Load() {
			t.Fatal("cluster lease not released")
		}
	})
}

func TestContinuationCancellationReleasesQueue(t *testing.T) {
	for _, cluster := range []bool{false, true} {
		t.Run(map[bool]string{false: "local", true: "cluster"}[cluster], func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				g := NewTurnGate(QueueSerial, 0, discardLogger())
				var first *Lease
				if cluster {
					leaser := &fakeLeaser{}
					leaser.hold("chat")
					g.WithLeaser(leaser, time.Hour)
				} else {
					first, _ = g.Acquire(context.Background(), "chat", "active", "text")
				}
				ctx, cancel := context.WithCancel(context.Background())
				done := make(chan struct{})
				go func() {
					defer close(done)
					l, d := g.acquireContinuation(ctx, "chat", "resume")
					if l != nil || d != Dropped || !errors.Is(ctx.Err(), context.Canceled) {
						t.Errorf("cancelled admission: %v, %v, %v", l, d, ctx.Err())
					}
				}()
				synctest.Wait()
				cancel()
				<-done
				first.Release()
				g.mu.Lock()
				defer g.mu.Unlock()
				if len(g.sessions) != 0 {
					t.Fatal("cancelled continuation left a held session")
				}
			})
		})
	}
}

func TestIdleContinuationStartsWithoutDebounce(t *testing.T) {
	for _, mode := range []QueueMode{QueueDebounce, QueueSmart} {
		t.Run(string(mode), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				g := NewTurnGate(mode, time.Second, discardLogger())
				start := time.Now()
				l, d := g.acquireContinuation(context.Background(), "chat", "resume")
				if d != Admitted || time.Since(start) != 0 {
					t.Fatalf("idle continuation: %v after %v", d, time.Since(start))
				}
				l.Release()
			})
		})
	}
}

func TestCancelledIdleContinuationDoesNotAcquireGate(t *testing.T) {
	g := NewTurnGate(QueueSerial, 0, discardLogger())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if l, d := g.acquireContinuation(ctx, "chat", "resume"); l != nil || d != Dropped {
		t.Fatalf("cancelled continuation: %v, %v", l, d)
	}
	if len(g.sessions) != 0 {
		t.Fatal("cancelled continuation acquired the gate")
	}
}
