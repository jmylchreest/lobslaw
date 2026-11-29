package egress

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// The no-op client must not share http.DefaultTransport: a parallel test closing its httptest.Server closes that transport's idle connections and breaks this client's in-flight request.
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
