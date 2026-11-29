package egress

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// Sharing http.DefaultTransport let a parallel test's server Close break this client's requests.
func TestNoopClientDoesNotShareTheDefaultTransport(t *testing.T) {
	t.Parallel()
	client := newNoopProvider().For("mcp/fake").HTTPClient()
	if client.Transport == nil || client.Transport == http.DefaultTransport {
		t.Fatal("the no-op egress client uses http.DefaultTransport")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	defer srv.Close()
	resp, err := client.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("status = %d", resp.StatusCode)
	}
}
