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

func validEmailChannel() GatewayChannelConfig {
	return GatewayChannelConfig{
		Type: "email", Address: "bot@example.net", IMAPAddr: "imap.example.net:993", SMTPAddr: "smtp.example.net:465",
		PasswordRef: "env:MAIL_PASSWORD", TrustedAuthservIDs: []string{"mx.example.net"},
		UserScopes: map[string]string{"alice@example.com": "owner"},
	}
}

func TestEmailChannelValidation(t *testing.T) {
	cases := map[string]struct {
		edit func(*GatewayChannelConfig)
		ok   bool
	}{
		"valid":              {func(*GatewayChannelConfig) {}, true},
		"bad address":        {func(c *GatewayChannelConfig) { c.Address = "bot" }, false},
		"imap without port":  {func(c *GatewayChannelConfig) { c.IMAPAddr = "imap.example.net" }, false},
		"smtp missing":       {func(c *GatewayChannelConfig) { c.SMTPAddr = "" }, false},
		"no password ref":    {func(c *GatewayChannelConfig) { c.PasswordRef = "" }, false},
		"no trusted servers": {func(c *GatewayChannelConfig) { c.TrustedAuthservIDs = nil }, false},
		"negative interval":  {func(c *GatewayChannelConfig) { c.PollInterval = -1 }, false},
		"scope key not mail": {func(c *GatewayChannelConfig) { c.UserScopes = map[string]string{"alice": "owner"} }, false},
	}
	for name, tc := range cases {
		ch := validEmailChannel()
		tc.edit(&ch)
		cfg := Config{Gateway: GatewayConfig{Channels: []GatewayChannelConfig{ch}}}
		if err := cfg.Validate(); (err == nil) != tc.ok {
			t.Errorf("%s: err = %v, want ok=%v", name, err, tc.ok)
		}
	}
	two := Config{Gateway: GatewayConfig{Channels: []GatewayChannelConfig{validEmailChannel(), validEmailChannel()}}}
	if err := two.Validate(); err == nil {
		t.Error("two email channels accepted")
	}
}
