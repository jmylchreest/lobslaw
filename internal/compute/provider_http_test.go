package compute

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDoJSON(t *testing.T) {
	t.Parallel()
	const limit int64 = 64
	tests := []struct {
		name      string
		status    int
		body      string
		wantClass FailureClass
		wantError string
	}{
		{name: "normal", status: http.StatusOK, body: `{"text":"hello"}`},
		{name: "exact limit", status: http.StatusOK, body: `{"text":"hello"}` + strings.Repeat(" ", int(limit)-len(`{"text":"hello"}`))},
		{name: "oversized", status: http.StatusOK, body: `{"text":"hello"}` + strings.Repeat(" ", int(limit)), wantClass: FailurePermanent, wantError: "provider response body exceeds 64 byte limit"},
		{name: "oversized error status", status: http.StatusServiceUnavailable, body: strings.Repeat("x", int(limit)+1), wantClass: FailureTransient, wantError: "provider response body exceeds 64 byte limit"},
		{name: "malformed", status: http.StatusOK, body: `{`, wantClass: FailurePermanent, wantError: "malformed response"},
		{name: "trailing data", status: http.StatusOK, body: `{"text":"hello"} {}`, wantClass: FailurePermanent, wantError: "malformed response"},
		{name: "credential", status: http.StatusUnauthorized, body: "bad key", wantClass: FailureCredential, wantError: "HTTP 401"},
		{name: "quota", status: http.StatusTooManyRequests, body: "insufficient_quota", wantClass: FailureQuotaExhausted, wantError: "HTTP 429"},
		{name: "transient", status: http.StatusServiceUnavailable, body: "unavailable", wantClass: FailureTransient, wantError: "HTTP 503"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.body)
			}))
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://provider.example", nil)
			if err != nil {
				t.Fatal(err)
			}
			var out struct {
				Text string `json:"text"`
			}
			err = DoJSON(srv.Client(), req, &out, ProviderHTTPOptions{Operation: "test provider", MaxBytes: limit})
			if tt.wantError == "" {
				if err != nil {
					t.Fatal(err)
				}
				if out.Text != "hello" {
					t.Fatalf("text = %q, want hello", out.Text)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantError) {
				t.Fatalf("error = %v, want %q", err, tt.wantError)
			}
			if de, ok := errors.AsType[*DriverError](err); !ok || de.Class != tt.wantClass {
				t.Fatalf("error = %v, want explicit class %v", err, tt.wantClass)
			}
		})
	}
}

type providerHTTPTransport func(*http.Request) (*http.Response, error)

func (f providerHTTPTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

type providerTestBody struct {
	io.Reader
	read   int
	closed bool
}

func (b *providerTestBody) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	b.read += n
	return n, err
}

func (b *providerTestBody) Close() error { b.closed = true; return nil }

func TestProviderBodyLimitAndClosure(t *testing.T) {
	t.Parallel()
	const limit int64 = 32
	body := &providerTestBody{Reader: strings.NewReader(strings.Repeat("x", 1024))}
	client := &http.Client{Transport: providerHTTPTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: body}, nil
	})}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://provider.invalid", nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := DoProviderRequest(client, req, ProviderHTTPOptions{Operation: "binary", MaxBytes: limit})
	if err == nil || !strings.Contains(err.Error(), "exceeds 32 byte limit") || raw != nil {
		t.Fatalf("body = %q, error = %v", raw, err)
	}
	if body.read != int(limit)+1 || !body.closed {
		t.Fatalf("read = %d, closed = %v; want %d and true", body.read, body.closed, limit+1)
	}
}

func TestProviderTransportClassification(t *testing.T) {
	t.Parallel()
	for _, legacy := range []bool{false, true} {
		t.Run(fmt.Sprintf("legacy=%v", legacy), func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			client := &http.Client{Transport: providerHTTPTransport(func(*http.Request) (*http.Response, error) { return nil, ctx.Err() })}
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://provider.invalid", nil)
			if err != nil {
				t.Fatal(err)
			}
			opts := ProviderHTTPOptions{Operation: "cancelled"}
			want := FailurePermanent
			if legacy {
				opts.TransportError = Transient
				want = FailureTransient
			}
			var out any
			err = DoJSON(client, req, &out, opts)
			if !errors.Is(err, context.Canceled) || ClassifyFailure(err) != want {
				t.Fatalf("error = %v, class = %v, want cancellation and %v", err, ClassifyFailure(err), want)
			}
		})
	}
}

func TestProviderStatusDiagnosticBounded(t *testing.T) {
	t.Parallel()
	body := strings.Repeat("x", DiagnosticExcerptMaxBytes*2)
	srv := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, body)
	}))
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://provider.example", nil)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	err = DoJSON(srv.Client(), req, &out, ProviderHTTPOptions{Operation: "test"})
	if err == nil || ClassifyFailure(err) != FailureTransient || strings.Contains(err.Error(), body) {
		t.Fatalf("unbounded or misclassified diagnostic: %v", err)
	}
}

func TestSearchRejectsOversizedProviderResponse(t *testing.T) {
	t.Parallel()
	body := &providerTestBody{Reader: io.MultiReader(strings.NewReader(`{"results":[]}`), io.LimitReader(providerPaddingReader{}, MaxProviderJSONBytes))}
	client := &http.Client{Transport: providerHTTPTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: body}, nil
	})}
	driver := &exaSearchDriver{endpoint: "https://provider.invalid", cred: NewBearerCredential("test"), client: client}
	_, err := driver.Search(t.Context(), SearchRequest{Query: "test"})
	if err == nil || !strings.Contains(err.Error(), "provider response body exceeds") {
		t.Fatalf("error = %v, want oversized response error", err)
	}
	if body.read != int(MaxProviderJSONBytes)+1 || !body.closed {
		t.Fatalf("read = %d, closed = %v", body.read, body.closed)
	}
}

type providerPaddingReader struct{}

func (providerPaddingReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = ' '
	}
	return len(p), nil
}

func TestProviderReadFailure(t *testing.T) {
	t.Parallel()
	body := &providerTestBody{Reader: providerBrokenReader{}}
	client := &http.Client{Transport: providerHTTPTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: body}, nil
	})}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://provider.invalid", nil)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	err = DoJSON(client, req, &out, ProviderHTTPOptions{Operation: "broken"})
	if !errors.Is(err, io.ErrUnexpectedEOF) || ClassifyFailure(err) != FailureTransient || !body.closed {
		t.Fatalf("error = %v, closed = %v; want transient read failure and closed body", err, body.closed)
	}
}

type providerBrokenReader struct{}

func (providerBrokenReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestLLMRejectsOversizedProviderResponse(t *testing.T) {
	t.Parallel()
	body := &providerTestBody{Reader: io.MultiReader(strings.NewReader(`{"choices":[{"message":{"content":"ok"}}]}`), io.LimitReader(providerPaddingReader{}, MaxProviderJSONBytes))}
	client, err := NewLLMClient(LLMClientConfig{
		Endpoint: "https://provider.invalid", Model: "test",
		HTTPClient: &http.Client{Transport: providerHTTPTransport(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: body}, nil
		})},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Chat(t.Context(), ChatRequest{})
	if err == nil || !strings.Contains(err.Error(), "provider response body exceeds") {
		t.Fatalf("error = %v, want oversized response error", err)
	}
	if body.read != int(MaxProviderJSONBytes)+1 || !body.closed {
		t.Fatalf("read = %d, closed = %v", body.read, body.closed)
	}
}
