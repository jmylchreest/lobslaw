package egress

import (
	"slices"
	"testing"
)

func TestSubprocessProxyEnvSetsEveryCaseAndNoBypass(t *testing.T) {
	t.Parallel()
	got := SubprocessProxyEnv("http://r:s@127.0.0.1:1")
	want := []string{
		"HTTPS_PROXY=http://r:s@127.0.0.1:1", "https_proxy=http://r:s@127.0.0.1:1",
		"HTTP_PROXY=http://r:s@127.0.0.1:1", "http_proxy=http://r:s@127.0.0.1:1",
		"NO_PROXY=", "no_proxy=",
	}
	if !slices.Equal(got, want) {
		t.Errorf("env = %q, want %q", got, want)
	}
	if SubprocessProxyEnv("") != nil {
		t.Error("no proxy must add no variables")
	}
}
