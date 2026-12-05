package dashscope

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/coder/websocket"

	"github.com/jmylchreest/lobslaw/internal/compute"
)

func TestSpeakStreamLimit(t *testing.T) {
	const limit int64 = 64
	for _, size := range []int{int(limit), int(limit) + 1} {
		t.Run(fmt.Sprintf("bytes=%d", size), func(t *testing.T) {
			srv := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, err := websocket.Accept(w, r, nil)
				if err != nil {
					t.Errorf("accept: %v", err)
					return
				}
				defer func() { _ = conn.CloseNow() }()
				for remaining := size; remaining > 0; {
					frame := make([]byte, min(remaining, 32))
					if err := conn.Write(r.Context(), websocket.MessageBinary, frame); err != nil {
						return
					}
					remaining -= len(frame)
				}
				_ = conn.Write(r.Context(), websocket.MessageText, event("test", "task-finished", "", ""))
			}))
			conn, _, err := websocket.Dial(t.Context(), "ws://provider.example", &websocket.DialOptions{HTTPClient: srv.Client()})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.CloseNow() }()
			d := &SpeakDriver{}
			art, err := d.collect(t.Context(), conn, "test", "text", "mp3", limit)
			if int64(size) <= limit {
				if err != nil {
					t.Fatal(err)
				}
				if len(art.Bytes) != size {
					t.Fatalf("audio length = %d, want %d", len(art.Bytes), size)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "provider response body exceeds") || compute.ClassifyFailure(err) != compute.FailurePermanent {
				t.Fatalf("error = %v, want permanent oversized response error", err)
			}
		})
	}
}
