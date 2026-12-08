package config

import "testing"

func TestIngestIsOnlyAcceptedOnWebhooks(t *testing.T) {
	off := false
	for typ, ok := range map[string]bool{"webhook": true, "telegram": false, "rest": false} {
		cfg := Config{Gateway: GatewayConfig{Channels: []GatewayChannelConfig{{Type: typ, Ingest: &off}}}}
		if err := cfg.Validate(); (err == nil) != ok {
			t.Errorf("%s: ingest accepted=%v, want %v (%v)", typ, err == nil, ok, err)
		}
	}
}

// `lobslaw signal link` and the node each pick a Signal entry; with two,
// they could provision and run different accounts and data directories.
func TestOnlyOneSignalChannelIsAccepted(t *testing.T) {
	one := Config{Gateway: GatewayConfig{Channels: []GatewayChannelConfig{{Type: "signal", Account: "+447700900123"}, {Type: "rest"}}}}
	if err := one.Validate(); err != nil {
		t.Fatalf("one signal channel refused: %v", err)
	}
	two := Config{Gateway: GatewayConfig{Channels: []GatewayChannelConfig{
		{Type: "signal", Account: "+447700900123"},
		{Type: "rest"},
		{Type: "signal", Account: "+447700900456", SignalDataDir: "/srv/other"},
	}}}
	if err := two.Validate(); err == nil {
		t.Fatal("two signal channels accepted")
	}
}
