package compute

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jmylchreest/lobslaw/internal/turn"
)

type limitTestDriver func(context.Context, ChatRequest) (*ChatResponse, error)

func (f limitTestDriver) Chat(ctx context.Context, req ChatRequest) (*ChatResponse, error) {
	return f(ctx, req)
}

func newLimitedTestDriver(t *testing.T, limit int, fn limitTestDriver) ChatDriver {
	t.Helper()
	set := NewDriverSet()
	set.RegisterChat("test", func(ChatDriverConfig) (ChatDriver, error) { return fn, nil })
	driver, err := set.Chat("test", ChatDriverConfig{MaxConcurrent: limit})
	if err != nil {
		t.Fatal(err)
	}
	return driver
}

func TestProviderConcurrencyWaitAndIndependence(t *testing.T) {
	t.Parallel()
	for _, limit := range []int{0, 1} {
		name := "limited"
		if limit == 0 {
			name = "unlimited"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				release := make(chan struct{})
				done := make(chan error, 2)
				var calls atomic.Int32
				primary := newLimitedTestDriver(t, limit, func(context.Context, ChatRequest) (*ChatResponse, error) {
					calls.Add(1)
					<-release
					return &ChatResponse{}, nil
				})
				roles, err := NewRoleMap(primary, nil)
				if err != nil {
					t.Fatal(err)
				}
				go func() { _, err := roles.For(RoleMain).Chat(t.Context(), ChatRequest{}); done <- err }()
				synctest.Wait()
				go func() { _, err := roles.For(RoleReview).Chat(t.Context(), ChatRequest{}); done <- err }()
				synctest.Wait()
				wantCalls := int32(1)
				if limit == 0 {
					wantCalls = 2
				}
				if calls.Load() != wantCalls {
					t.Errorf("in-flight calls = %d, want %d", calls.Load(), wantCalls)
				}
				independent := newLimitedTestDriver(t, 1, func(context.Context, ChatRequest) (*ChatResponse, error) { return &ChatResponse{}, nil })
				if _, err := independent.Chat(t.Context(), ChatRequest{}); err != nil {
					t.Errorf("independent provider: %v", err)
				}
				close(release)
				for range 2 {
					if err := <-done; err != nil {
						t.Fatal(err)
					}
				}
				if calls.Load() != 2 {
					t.Fatalf("calls after release = %d", calls.Load())
				}
			})
		})
	}
}

func TestProviderConcurrencyWaitDoesNotCoolDown(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"queued", "cancelled", "caller deadline", "attempt deadline"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				release := make(chan struct{})
				firstDone := make(chan error, 1)
				var calls atomic.Int32
				driver := newLimitedTestDriver(t, 1, func(context.Context, ChatRequest) (*ChatResponse, error) {
					if calls.Add(1) == 1 {
						<-release
					}
					return &ChatResponse{}, nil
				})
				go func() { _, err := driver.Chat(t.Context(), ChatRequest{}); firstDone <- err }()
				synctest.Wait()
				a, backupCalls := twoProviderAgent(t, nil)
				a.cfg.Health = NewProviderHealth()
				a.cfg.Providers.Register(ProviderEntry{Label: "primary", Backup: "backup", Client: driver})
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if mode == "caller deadline" {
					var stop context.CancelFunc
					ctx, stop = context.WithTimeout(ctx, time.Second)
					defer stop()
				}
				if mode == "attempt deadline" {
					a.cfg.Roles = &RoleMap{defaultTimeout: time.Second}
				}
				done := make(chan error, 1)
				go func() { _, err := a.dispatchWithBackup(ctx, ChatRequest{}); done <- err }()
				synctest.Wait()
				switch mode {
				case "cancelled":
					cancel()
				case "queued":
					// A lone queue outlasts any fixed bound, then runs once the slot frees.
					synctest.Sleep(time.Minute)
					select {
					case err := <-done:
						t.Fatalf("queued call gave up: %v", err)
					default:
					}
					close(release)
				default:
					synctest.Sleep(time.Second)
				}
				err := <-done
				switch mode {
				case "cancelled", "caller deadline":
					want := context.Canceled
					if mode == "caller deadline" {
						want = context.DeadlineExceeded
					}
					if !errors.Is(err, want) || len(*backupCalls) != 0 {
						t.Errorf("cancelled waiter: error=%v, backup calls=%v", err, *backupCalls)
					}
				case "queued":
					if err != nil || len(*backupCalls) != 0 || calls.Load() != 2 {
						t.Errorf("queued call: error=%v, backup calls=%v, primary calls=%d", err, *backupCalls, calls.Load())
					}
				default:
					if err != nil || len(*backupCalls) != 1 {
						t.Errorf("timed-out waiter did not fail over: error=%v, backup calls=%v", err, *backupCalls)
					}
				}
				if !a.cfg.Health.Available("primary") || (mode != "queued" && calls.Load() != 1) {
					t.Error("waiter reached provider or caused cooldown")
				}
				if mode != "queued" {
					close(release)
				}
				if err := <-firstDone; err != nil {
					t.Fatal(err)
				}
				if _, err := driver.Chat(t.Context(), ChatRequest{}); err != nil {
					t.Fatal(err)
				}
			})
		})
	}
}

func TestProviderConcurrencyReleasesOnErrorAndPanic(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"error", "panic"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				first := true
				driver := newLimitedTestDriver(t, 1, func(context.Context, ChatRequest) (*ChatResponse, error) {
					if first {
						first = false
						if mode == "panic" {
							panic("broken driver")
						}
						return nil, io.ErrUnexpectedEOF
					}
					return &ChatResponse{}, nil
				})
				if mode == "panic" {
					func() {
						defer func() {
							if recover() == nil {
								t.Error("driver panic was swallowed")
							}
						}()
						_, _ = driver.Chat(t.Context(), ChatRequest{}) // The panic is the assertion.
					}()
				} else if _, err := driver.Chat(t.Context(), ChatRequest{}); !errors.Is(err, io.ErrUnexpectedEOF) {
					t.Errorf("error = %v", err)
				}
				if _, err := driver.Chat(t.Context(), ChatRequest{}); err != nil {
					t.Fatalf("slot leaked: %v", err)
				}
			})
		})
	}
}

func TestProviderConcurrencyReleasesOnEarlyBodyClose(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		reader, writer := io.Pipe()
		defer func() { _ = writer.Close() }() // The reader closes early in this test.
		var calls atomic.Int32
		client, err := NewLLMClient(LLMClientConfig{Endpoint: "https://provider.invalid", HTTPClient: &http.Client{
			Transport: providerHTTPTransport(func(*http.Request) (*http.Response, error) {
				if calls.Add(1) == 1 {
					return &http.Response{StatusCode: http.StatusOK, Body: reader}, nil
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"choices":[{"message":{"content":"ok"}}]}`))}, nil
			}),
		}})
		if err != nil {
			t.Fatal(err)
		}
		driver := newLimitedTestDriver(t, 1, client.Chat)
		firstDone, secondDone := make(chan error, 1), make(chan error, 1)
		go func() { _, err := driver.Chat(t.Context(), ChatRequest{}); firstDone <- err }()
		synctest.Wait()
		go func() { _, err := driver.Chat(t.Context(), ChatRequest{}); secondDone <- err }()
		synctest.Wait()
		if calls.Load() != 1 {
			t.Error("slot released before response body ended")
		}
		if err := reader.Close(); err != nil {
			t.Fatal(err)
		}
		if err := <-firstDone; err == nil {
			t.Error("closed body did not interrupt the call")
		}
		if err := <-secondDone; err != nil {
			t.Fatalf("early close leaked slot: %v", err)
		}
	})
}

func TestProviderConcurrencyQueueNotice(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		// The first two calls hold their slots so the third caller waits behind both.
		releaseFirst, releaseSecond := make(chan struct{}), make(chan struct{})
		var calls atomic.Int32
		driver := newLimitedTestDriver(t, 1, func(context.Context, ChatRequest) (*ChatResponse, error) {
			switch calls.Add(1) {
			case 1:
				<-releaseFirst
			case 2:
				<-releaseSecond
			}
			return &ChatResponse{}, nil
		})
		var mu sync.Mutex
		notices := map[string][]int{}
		record := func(who string, ahead int) {
			mu.Lock()
			defer mu.Unlock()
			notices[who] = append(notices[who], ahead)
		}
		saw := func(who string) []int {
			mu.Lock()
			defer mu.Unlock()
			return slices.Clone(notices[who])
		}
		firstDone, secondDone, thirdDone := make(chan error, 1), make(chan error, 1), make(chan error, 1)
		go func() {
			_, err := driver.Chat(turn.WithQueueNotice(t.Context(), func(ahead int) { record("first", ahead) }), ChatRequest{})
			firstDone <- err
		}()
		synctest.Wait()
		go func() {
			_, err := driver.Chat(turn.WithQueueNotice(t.Context(), func(ahead int) { record("second", ahead) }), ChatRequest{})
			secondDone <- err
		}()
		synctest.Wait()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go func() {
			_, err := driver.Chat(turn.WithQueueNotice(ctx, func(ahead int) { record("third", ahead) }), ChatRequest{})
			thirdDone <- err
		}()
		synctest.Wait()
		// The slot holder is never queued; the waiters count requests ahead of them.
		if got := saw("first"); len(got) != 0 {
			t.Errorf("slot holder was notified: %v", got)
		}
		if got := saw("second"); !slices.Equal(got, []int{1}) {
			t.Errorf("first waiter notices = %v, want [1]", got)
		}
		if got := saw("third"); !slices.Equal(got, []int{2}) {
			t.Errorf("second waiter notices = %v, want [2]", got)
		}
		close(releaseFirst)
		synctest.Wait()
		if got := saw("second"); !slices.Equal(got, []int{1, -1}) {
			t.Errorf("first waiter notices after release = %v, want [1 -1]", got)
		}
		if got := saw("third"); !slices.Equal(got, []int{2, 1}) {
			t.Errorf("second waiter notices after release = %v, want [2 1]", got)
		}
		// Cancelling a waiter leaves the slot accounting intact.
		cancel()
		if err := <-thirdDone; !errors.Is(err, errProviderBusy) || !errors.Is(err, context.Canceled) {
			t.Errorf("cancelled waiter: %v", err)
		}
		close(releaseSecond)
		if err := <-secondDone; err != nil {
			t.Fatal(err)
		}
		fourthDone := make(chan error, 1)
		go func() {
			_, err := driver.Chat(turn.WithQueueNotice(t.Context(), func(ahead int) { record("fourth", ahead) }), ChatRequest{})
			fourthDone <- err
		}()
		synctest.Wait()
		if err := <-fourthDone; err != nil {
			t.Fatalf("fourth call after the cancel: %v", err)
		}
		if got := saw("fourth"); len(got) != 0 {
			t.Errorf("fourth call queued behind nobody: %v", got)
		}
	})
}

func TestProviderConcurrencyUnlimitedNeverNotices(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var notices atomic.Int32
		driver := newLimitedTestDriver(t, 0, func(context.Context, ChatRequest) (*ChatResponse, error) {
			return &ChatResponse{}, nil
		})
		done := make(chan error, 3)
		for range 3 {
			go func() {
				_, err := driver.Chat(turn.WithQueueNotice(t.Context(), func(int) { notices.Add(1) }), ChatRequest{})
				done <- err
			}()
		}
		synctest.Wait()
		for range 3 {
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
		if got := notices.Load(); got != 0 {
			t.Errorf("unlimited provider sent %d queue notices, want 0", got)
		}
	})
}

func TestQueueNoticeNothingFollowsTheStart(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var mu sync.Mutex
		var got []int
		hold := make(chan struct{})
		box := newNoticeBox(func(ahead int) {
			if ahead == 2 {
				<-hold
			}
			mu.Lock()
			defer mu.Unlock()
			got = append(got, ahead)
		})
		box.post(2)
		synctest.Wait()
		// With the first notice still being delivered, 1 is replaced by the
		// start and the 3 that follows the start is dropped.
		box.post(1)
		box.post(-1)
		box.post(3)
		close(hold)
		synctest.Wait()
		mu.Lock()
		defer mu.Unlock()
		if !slices.Equal(got, []int{2, -1}) {
			t.Fatalf("notices = %v, want [2 -1]", got)
		}
	})
}

func TestProviderConcurrencySlowNoticeDoesNotHoldRelease(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		releaseFirst, unblockNotice := make(chan struct{}), make(chan struct{})
		var calls atomic.Int32
		driver := newLimitedTestDriver(t, 1, func(context.Context, ChatRequest) (*ChatResponse, error) {
			if calls.Add(1) == 1 {
				<-releaseFirst
			}
			return &ChatResponse{}, nil
		})
		firstDone, secondDone := make(chan error, 1), make(chan error, 1)
		go func() { _, err := driver.Chat(t.Context(), ChatRequest{}); firstDone <- err }()
		synctest.Wait()
		// The waiter's progress sink stalls, as a blocked SSE or gRPC write would.
		var seen atomic.Int32
		slow := turn.WithQueueNotice(t.Context(), func(int) {
			seen.Add(1)
			<-unblockNotice
		})
		go func() { _, err := driver.Chat(slow, ChatRequest{}); secondDone <- err }()
		synctest.Wait()
		close(releaseFirst)
		synctest.Wait()
		select {
		case err := <-firstDone:
			if err != nil {
				t.Fatal(err)
			}
		default:
			t.Fatal("the finished call waited for another chat's progress sink")
		}
		select {
		case err := <-secondDone:
			if err != nil {
				t.Fatal(err)
			}
		default:
			t.Fatal("the waiter did not run while its own sink was stalled")
		}
		close(unblockNotice)
		synctest.Wait()
		if seen.Load() < 1 {
			t.Fatal("the waiter was never told its position")
		}
	})
}
