package gateway

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/hearth"
	"github.com/jmylchreest/lobslaw/pkg/config"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

type failingNotificationBots struct {
	stubBots
	err error
}

func (b failingNotificationBots) List(context.Context) ([]*pb.BotRecord, error) { return nil, b.err }

func TestPushNotificationPageIncludesHearthReminderOnceAndHonorsQuietHours(t *testing.T) {
	h, err := hearth.Open(t.TempDir(), hearth.Options{})
	if err != nil {
		t.Fatal(err)
	}
	const owner = "user:alice"
	id, err := h.PostReminder(t.Context(), owner, "fern", "workshop", "stretch", "Time to stretch.", false)
	if err != nil {
		t.Fatal(err)
	}
	s := NewServer(RESTConfig{Hearth: h, Users: []config.UserConfig{{ID: "alice"}}}, nil)
	page, err := s.pushNotificationPage(t.Context(), owner, "")
	if err != nil || len(page.Events) != 1 || page.Events[0].ID != "hearth:"+id || page.Events[0].URL != "/inbox/"+id {
		t.Fatalf("missing reminder: %+v, %v", page, err)
	}
	page, err = s.pushNotificationPage(t.Context(), owner, encodeNotificationCursor("fern", "older"))
	if err != nil || len(page.Events) != 0 {
		t.Fatalf("reminder repeated on continuation: %+v, %v", page, err)
	}
	down := errors.New("notification source unavailable")
	s.cfg.Bots = failingNotificationBots{err: down}
	page, err = s.pushNotificationPage(t.Context(), owner, "")
	if !errors.Is(err, down) || len(page.Events) != 0 {
		t.Fatalf("underlying error was masked: %+v, %v", page, err)
	}
	now := time.Now().UTC()
	body := `{"timezone":"UTC","quietStart":"` + now.Add(-time.Hour).Format("15:04") + `","quietEnd":"` + now.Add(time.Hour).Format("15:04") + `"}`
	w := httptest.NewRecorder()
	h.Serve(w, httptest.NewRequest(http.MethodPost, "/v1/hearth/settings", strings.NewReader(body)), owner)
	if w.Code != http.StatusOK {
		t.Fatalf("could not set quiet hours: %s", w.Body)
	}
	page, err = s.pushNotificationPage(t.Context(), owner, "")
	if err != nil || len(page.Events) != 0 || page.Next != "" {
		t.Fatalf("quiet hours did not suppress dispatch: %+v, %v", page, err)
	}
}
