package oauth

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/egress"
)

func TestProviderHTTPClient(t *testing.T) {
	server := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"login":"octocat"}`)) }))
	injected := server.Client()
	p := GitHub()
	p.HTTPClient = injected
	if subject, err := FetchSubject(t.Context(), p, &TokenResponse{AccessToken: "access"}); err != nil || subject != "octocat" {
		t.Fatalf("injected subject client: %s %v", subject, err)
	}
	if p.httpClient() != injected {
		t.Fatal("connector egress client ignored")
	}
	p.HTTPClient = nil
	if p.httpClient() != egress.ForOAuth("github").HTTPClient() {
		t.Fatal("legacy egress client changed")
	}
}
