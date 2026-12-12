package config

import (
	"errors"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestChannelQuestionsOptIn(t *testing.T) {
	for _, kind := range []string{"telegram", "slack", "signal", "webhook"} {
		cfg := Config{Gateway: GatewayConfig{Channels: []GatewayChannelConfig{{Type: kind, AllowQuestions: true}}}}
		err := cfg.validateGatewayChannels()
		if kind == "telegram" || kind == "slack" {
			if err != nil {
				t.Fatal(err)
			}
		} else if !errors.Is(err, types.ErrInvalidConfig) || !strings.Contains(err.Error(), kind) {
			t.Errorf("%s: %v", kind, err)
		}
	}
}
