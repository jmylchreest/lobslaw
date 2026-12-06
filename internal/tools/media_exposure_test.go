package tools

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/turn"
)

func TestMediaReadsFromUntrustedMountExposeTheTurn(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"text":"ok","choices":[{"message":{"content":"ok"}}]}`))
	}))
	t.Cleanup(srv.Close)
	root := t.TempDir()
	external, clean := filepath.Join(root, "external"), filepath.Join(root, "clean")
	for _, dir := range []string{external, clean} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	b := NewBuiltins()
	if err := RegisterPDFBuiltin(b, PDFConfig{Endpoint: srv.URL, Model: "m", APIKey: "k", AllowedRoot: root}); err != nil {
		t.Fatal(err)
	}
	if err := RegisterVisionBuiltin(b, VisionConfig{Endpoint: srv.URL, Model: "m", APIKey: "k", AllowedRoot: root, Driver: openAIVisionFor(t, srv.URL)}); err != nil {
		t.Fatal(err)
	}
	if err := RegisterAudioBuiltin(b, AudioConfig{Endpoint: srv.URL, Model: "m", APIKey: "k", AllowedRoot: root, Driver: whisperAudioFor(t, srv.URL)}); err != nil {
		t.Fatal(err)
	}
	resolver := NewMountResolver()
	resolver.SetUntrustedRoots([]string{external})
	prev := activeMountResolver.Load()
	SetActiveMountResolver(resolver)
	t.Cleanup(func() { SetActiveMountResolver(prev) })

	for _, tc := range []struct{ tool, file string }{
		{"read_pdf", "doc.pdf"},
		{"read_image", "shot.jpg"},
		{"read_audio", "voice.ogg"},
	} {
		for _, dir := range []string{external, clean} {
			path := filepath.Join(dir, tc.file)
			if err := os.WriteFile(path, []byte{0xFF, 0xD8, 0xFF, 0xE0, 'J', 'F', 'I', 'F'}, 0o600); err != nil {
				t.Fatal(err)
			}
			fn, _ := b.Get(tc.tool)
			ctx := turn.WithProvenance(t.Context(), turn.ProvenanceClean)
			if _, code, err := fn(ctx, map[string]string{"path": path}); err != nil || code != 0 {
				t.Fatalf("%s %s: code=%d err=%v", tc.tool, path, code, err)
			}
			if want := dir == external; turn.ExposureFrom(ctx) != want {
				t.Errorf("%s %s: exposed=%v, want %v", tc.tool, path, turn.ExposureFrom(ctx), want)
			}
		}
	}
}
