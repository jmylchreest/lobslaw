package config

import (
	"testing"
	"time"
)

func TestTelegramEditWindowLoadsDuration(t *testing.T) {
	t.Parallel()
	path := writeTempConfig(t, miniConfig+"\n[gateway]\ntelegram_edit_window = \"2m\"\n")
	cfg, err := Load(LoadOptions{Path: path, SkipEnv: true})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Gateway.TelegramEditWindow != 2*time.Minute {
		t.Fatalf("edit window = %v", cfg.Gateway.TelegramEditWindow)
	}
}
