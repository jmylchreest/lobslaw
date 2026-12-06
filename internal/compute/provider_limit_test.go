package compute

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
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
