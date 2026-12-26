package node

import (
	"testing"

	"github.com/jmylchreest/lobslaw/pkg/config"
)

func TestGatewayRESTScope(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, rest, shared, want string }{
		{"legacy", "", "family", "family"},
		{"REST override", "public", "", "public"},
		{"strict override", " ", "public", " "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := gatewayRESTScope(config.GatewayConfig{AnonymousRESTScope: tc.rest, UnknownUserScope: tc.shared}); got != tc.want {
				t.Fatalf("scope=%q want %q", got, tc.want)
			}
		})
	}
}
