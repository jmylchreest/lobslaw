package node

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/binaries"
	"github.com/jmylchreest/lobslaw/internal/tools"
)

type countingTransport struct{ hits atomic.Int32 }

func (c *countingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	c.hits.Add(1)
	return &http.Response{StatusCode: http.StatusInternalServerError, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
}

func TestAutoInstallBinaryBootPinning(t *testing.T) {
	const sum = "sha256:0000000000000000000000000000000000000000000000000000000000000000"
	url := "https://example.invalid/releases/download/v{{version}}/tool_{{version}}.tar.gz"
	spec := func(checksum string) []binaries.InstallSpec {
		return []binaries.InstallSpec{{OS: runtime.GOOS, Arch: runtime.GOARCH, Manager: "gh-release", Package: "tool", URL: url, Checksum: checksum}}
	}
	tests := []struct {
		name     string
		version  string
		install  []binaries.InstallSpec
		wantHTTP bool
		wantWarn bool
	}{
		{"no checksum is skipped", "1.2.3", spec(""), false, true},
		{"latest without checksum is skipped", "latest", spec(""), false, true},
		{"latest with checksum is skipped", "latest", spec(sum), false, true},
		{"pinned with checksum installs", "1.2.3", spec(sum), true, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rt := &countingTransport{}
			var logs bytes.Buffer
			log := slog.New(slog.NewTextHandler(&logs, nil))
			prefix := t.TempDir()
			sat := binaries.New(binaries.Config{HTTPClient: &http.Client{Transport: rt}, Logger: log, InstallPrefix: prefix})
			n := &Node{log: log}
			n.cfg.Security.BinaryInstallPrefix = prefix
			decl := tools.BinaryDeclaration{Name: "lobslaw-boot-pin-test", Version: tt.version, Install: tt.install}

			n.autoInstallBinary(t.Context(), sat, decl.Name, decl)

			if got := rt.hits.Load() > 0; got != tt.wantHTTP {
				t.Errorf("HTTP requests made = %v, want %v", got, tt.wantHTTP)
			}
			warned := strings.Contains(logs.String(), "gh-release install skipped at boot") && strings.Contains(logs.String(), "lobslaw-boot-pin-test")
			if warned != tt.wantWarn {
				t.Errorf("skip warning = %v, want %v; logs:\n%s", warned, tt.wantWarn, logs.String())
			}
		})
	}
}
