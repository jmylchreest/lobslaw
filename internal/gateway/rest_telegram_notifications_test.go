package gateway

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/hearth"
	"github.com/jmylchreest/lobslaw/pkg/config"
)

// A complete empty page in quiet hours would retire every sent receipt, so it must be Incomplete.
func TestTelegramNotificationPageHonoursQuietHours(t *testing.T) {
	h, err := hearth.Open(t.TempDir(), hearth.Options{})
	if err != nil {
		t.Fatal(err)
	}
	const owner = "user:alice"
	down := errors.New("notification source unavailable")
	s := NewServer(RESTConfig{Hearth: h, Users: []config.UserConfig{{ID: "alice"}}, Bots: failingNotificationBots{err: down}}, nil)
	// The registry's error coming back proves the source was consulted.
	page, err := s.telegramNotificationPage(t.Context(), owner, "")
	if !errors.Is(err, down) || page.Incomplete {
		t.Fatalf("page did not come from the notification source unchanged: %+v, %v", page, err)
	}
	now := time.Now().UTC()
	body := `{"timezone":"UTC","quietStart":"` + now.Add(-time.Hour).Format("15:04") + `","quietEnd":"` + now.Add(time.Hour).Format("15:04") + `"}`
	w := httptest.NewRecorder()
	h.Serve(w, httptest.NewRequest(http.MethodPost, "/v1/hearth/settings", strings.NewReader(body)), owner)
	if w.Code != http.StatusOK {
		t.Fatalf("could not set quiet hours: %s", w.Body)
	}
	// No error now proves the source was not consulted.
	page, err = s.telegramNotificationPage(t.Context(), owner, "")
	if err != nil || !page.Incomplete || len(page.Events) != 0 || page.Next != "" {
		t.Fatalf("quiet hours must yield an incomplete empty page: %+v, %v", page, err)
	}
}
