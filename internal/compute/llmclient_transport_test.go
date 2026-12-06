package compute

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

func TestLLMTransportFailuresFailOverAndCoolDown(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		err  error
		body bool
	}{
		{name: "refused", err: &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}},
		{name: "DNS", err: &net.DNSError{Err: "no such host", Name: "provider.invalid"}},
		{name: "TLS record", err: tls.RecordHeaderError{}, body: true},
		{name: "TLS alert", err: tls.AlertError(40), body: true},
		{name: "TLS verification", err: &tls.CertificateVerificationError{Err: errors.New("untrusted certificate")}, body: true},
		{name: "reset", err: syscall.ECONNRESET, body: true},
		{name: "EOF", err: io.EOF},
		{name: "unexpected EOF", err: io.ErrUnexpectedEOF, body: true},
		{name: "deadline", err: context.DeadlineExceeded, body: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			client, err := NewLLMClient(LLMClientConfig{Endpoint: "https://provider.invalid", HTTPClient: &http.Client{
				Transport: providerHTTPTransport(func(*http.Request) (*http.Response, error) {
					if tt.body {
						return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(transportErrorReader{err: tt.err})}, nil
					}
					return nil, tt.err
				}),
			}})
			if err != nil {
				t.Fatal(err)
			}
			a, calls := twoProviderAgent(t, nil)
			a.cfg.Health = NewProviderHealth()
			a.cfg.Providers.Register(ProviderEntry{Label: "primary", Backup: "backup", Client: client})
			resp, err := a.dispatchWithBackup(t.Context(), ChatRequest{})
			if err != nil {
				t.Fatal(err)
			}
			if resp.resp.Content != "ok from backup" || len(*calls) != 1 {
				t.Fatalf("backup not used: %+v, calls %v", resp, *calls)
			}
			if a.cfg.Health.Available("primary") {
				t.Fatal("transport failure did not record cooldown")
			}
		})
	}
}

type transportErrorReader struct{ err error }

func (r transportErrorReader) Read([]byte) (int, error) { return 0, r.err }

func TestLLMProviderTimeoutAndCallerCancellation(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"provider timeout", "client timeout", "caller cancellation", "caller deadline", "body cancellation"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if mode == "caller deadline" {
					var stop context.CancelFunc
					ctx, stop = context.WithTimeout(ctx, time.Second)
					defer stop()
				}
				hc := &http.Client{Transport: providerHTTPTransport(func(req *http.Request) (*http.Response, error) {
					if mode == "caller cancellation" || mode == "body cancellation" {
						cancel()
					}
					if mode == "body cancellation" {
						return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(transportErrorReader{err: ctx.Err()})}, nil
					}
					<-req.Context().Done()
					return nil, req.Context().Err()
				})}
				if mode == "client timeout" {
					hc.Timeout = time.Second
				}
				client, err := NewLLMClient(LLMClientConfig{Endpoint: "https://provider.invalid", Timeout: time.Second, HTTPClient: hc})
				if err != nil {
					t.Fatal(err)
				}
				a, calls := twoProviderAgent(t, nil)
				a.cfg.Health = NewProviderHealth()
				a.cfg.Providers.Register(ProviderEntry{Label: "primary", Backup: "backup", Client: client})
				// Call Chat directly so this also exercises its own timeout, without the agent's cap.
				_, callErr := client.Chat(ctx, ChatRequest{})
				if callErr == nil {
					t.Fatal("expected transport error")
				}
				if mode == "provider timeout" || mode == "client timeout" {
					if de, ok := errors.AsType[*DriverError](callErr); !ok || de.Class != FailureTransient {
						t.Fatalf("timeout class = %v", ClassifyFailure(callErr))
					}
					if _, err := a.dispatchWithBackup(ctx, ChatRequest{}); err != nil {
						t.Fatal(err)
					}
					if len(*calls) != 1 || a.cfg.Health.Available("primary") {
						t.Fatal("timeout must fail over and cool down")
					}
				} else {
					if ClassifyFailure(callErr) != FailurePermanent {
						t.Fatalf("caller cancellation class = %v", ClassifyFailure(callErr))
					}
					if _, err := a.dispatchWithBackup(ctx, ChatRequest{}); err == nil {
						t.Fatal("cancelled call succeeded")
					}
					if len(*calls) != 0 || !a.cfg.Health.Available("primary") {
						t.Fatal("caller cancellation failed over or cooled down")
					}
				}
			})
		})
	}
}
