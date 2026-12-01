package lifecycle

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

func TestRecoverTurnsPanicIntoError(t *testing.T) {
	t.Parallel()
	want := errors.New("plain failure")
	for _, tc := range []struct {
		name string
		fn   func() error
		want error
	}{
		{"panic", func() error { panic("boom") }, ErrPanic},
		{"error", func() error { return want }, want},
		{"success", func() error { return nil }, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := Recover(discard, tc.fn); !errors.Is(got, tc.want) {
				t.Fatalf("Recover = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSlotsRefuseBeyondCap(t *testing.T) {
	t.Parallel()
	s := NewSlots(2)
	for range 2 {
		if !s.TryAcquire() {
			t.Fatal("a slot under the cap was refused")
		}
	}
	if s.TryAcquire() {
		t.Fatal("a third slot was granted with a cap of two")
	}
	s.Release()
	if !s.TryAcquire() {
		t.Fatal("a released slot was not reusable")
	}
}

func TestGroupStopWaitsForRunningWorkAndRefusesNewWork(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g := NewGroup(discard)
		var finished atomic.Bool
		g.Go(t.Context(), func(ctx context.Context) {
			<-ctx.Done()
			time.Sleep(time.Second)
			finished.Store(true)
		})
		if err := g.Stop(t.Context()); err != nil {
			t.Fatal(err)
		}
		if !finished.Load() {
			t.Fatal("Stop returned before running work finished")
		}
		if g.Go(t.Context(), func(context.Context) { t.Error("work ran after Stop") }) {
			t.Fatal("Go accepted work after Stop")
		}
	})
}

func TestGroupStopGivesUpAtDeadline(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g := NewGroup(discard)
		release := make(chan struct{})
		g.Go(t.Context(), func(context.Context) { <-release })
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if err := g.Stop(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Stop = %v, want the deadline", err)
		}
		close(release)
	})
}

func TestGroupContainsPanic(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g := NewGroup(discard)
		g.Go(t.Context(), func(context.Context) { panic("boom") })
		if err := g.Stop(t.Context()); err != nil {
			t.Fatal(err)
		}
	})
}

func TestNilGroupRunsWorkAndContainsPanic(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var g *Group
		ran := make(chan struct{})
		if !g.Go(t.Context(), func(context.Context) { close(ran) }) {
			t.Fatal("a nil group refused work")
		}
		<-ran
		g.Go(t.Context(), func(context.Context) { panic("boom") })
		synctest.Wait()
		if err := g.Stop(t.Context()); err != nil {
			t.Fatal(err)
		}
	})
}
