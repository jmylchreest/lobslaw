package main

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/mcp"
	"github.com/jmylchreest/lobslaw/pkg/config"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func loadWithManifest(t *testing.T, toml, manifest string) (*config.Config, error) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte(toml), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, mcp.ManifestFile), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(config.LoadOptions{Path: path, SkipEnv: true})
	if err != nil {
		t.Fatal(err)
	}
	return cfg, mergeMCPManifest(cfg, slog.New(slog.DiscardHandler))
}

func TestMCPManifestMergeKeepsEveryField(t *testing.T) {
	t.Parallel()
	cfg, err := loadWithManifest(t, "[mcp]\nallow_remote = true\n", `{"mcpServers":{
		"gmail":   {"command": "uvx", "trust_tier": "private", "networks": ["gmail.googleapis.com"]},
		"weather": {"url": "https://mcp.example.com/sse", "bearer_token": "env:WEATHER_TOKEN"}
	}}`)
	if err != nil {
		t.Fatal(err)
	}
	gmail, weather := cfg.MCP.Servers["gmail"], cfg.MCP.Servers["weather"]
	if gmail.TrustTier != types.TrustPrivate || len(gmail.Networks) != 1 {
		t.Errorf("gmail = %+v; trust_tier or networks lost in the merge", gmail)
	}
	if weather.URL != "https://mcp.example.com/sse" || weather.BearerToken != "env:WEATHER_TOKEN" {
		t.Errorf("weather = %+v; url or bearer_token lost in the merge", weather)
	}
}

func TestMCPManifestRemoteEntryMeetsTheBootCheck(t *testing.T) {
	t.Parallel()
	_, err := loadWithManifest(t, "", `{"mcpServers":{"weather":{"url":"https://mcp.example.com/sse"}}}`)
	if !errors.Is(err, config.ErrMCPRemoteDisabled) {
		t.Fatalf("err = %v; a .mcp.json url went remote without allow_remote", err)
	}
}
