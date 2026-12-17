package egress

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/stripe/smokescreen/pkg/smokescreen"

	"github.com/jmylchreest/lobslaw/pkg/config"
)

func TestGitHubEgress(t *testing.T) {
	if _, ok := Build(ACLInputs{}).Roles["integration/github"]; ok {
		t.Fatal("disabled connector has egress")
	}
	for _, api := range []string{"", "https://api.example.test/v3"} {
		hosts := Build(ACLInputs{GitHub: config.GitHubConfig{Enabled: true, APIBaseURL: api}}).Roles["integration/github"]
		expected := []string{"github.com", "api.github.com", GitHubArchiveHost}
		if api != "" {
			expected = []string{"github.com", "api.example.test"}
		}
		if !slices.Equal(hosts, expected) {
			t.Fatalf("hosts=%v", hosts)
		}
	}
	provider := &SmokescreenProvider{logger: slog.Default(), allowPrivateRanges: true, allowRanges: []string{"127.0.0.0/8"}}
	provider.activeACL.Store(buildSmokescreenACL(Build(ACLInputs{GitHub: config.GitHubConfig{Enabled: true}}), slog.Default()))
	cfg, err := buildSmokescreenConfig(provider, false)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/unlisted", nil)
	authenticate(req, provider, "integration/github")
	recorder := httptest.NewRecorder()
	smokescreen.BuildProxy(cfg).ServeHTTP(recorder, req)
	if recorder.Code != http.StatusProxyAuthRequired && recorder.Code != http.StatusForbidden {
		t.Fatalf("unlisted host not refused by proxy: HTTP %d: %s", recorder.Code, recorder.Body)
	}
}
