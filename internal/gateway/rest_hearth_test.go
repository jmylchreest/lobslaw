package gateway

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/hearth"
	"github.com/jmylchreest/lobslaw/pkg/auth"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type routineHistoryStore struct {
	tasks []*pb.ScheduledTaskRecord
	err   error
}

func (s routineHistoryStore) TasksForOwner(string) ([]*pb.ScheduledTaskRecord, error) {
	return s.tasks, s.err
}

func (s routineHistoryStore) TasksForOwners(owners []string) (map[string][]*pb.ScheduledTaskRecord, error) {
	out := map[string][]*pb.ScheduledTaskRecord{}
	for _, owner := range owners {
		out[owner] = s.tasks
	}
	return out, s.err
}

func TestCommonRoutineHistoryOwnerRead(t *testing.T) {
	t.Parallel()
	h, err := hearth.Open(t.TempDir(), hearth.Options{})
	if err != nil {
		t.Fatal(err)
	}
	owner := "user:test-user"
	seed := httptest.NewRecorder()
	h.Serve(seed, httptest.NewRequest(http.MethodPost, "/v1/hearth/schedules", strings.NewReader(`{"title":"Morning","outcome":"Check","bot":"worker","team":"ours","cadence":"daily","time":"09:00","timezone":"Europe/London"}`)), owner)
	if seed.Code != http.StatusOK {
		t.Fatalf("seed: %d %s", seed.Code, seed.Body.String())
	}
	v, err := auth.NewValidator(auth.Config{AllowHS256: true, HS256Secret: restTestSecret})
	if err != nil {
		t.Fatal(err)
	}
	routine := &pb.ScheduledTaskRecord{Id: "routine", Owner: "bot:worker", Name: "Bot brief", Schedule: "CRON_TZ=Europe/London 0 9 * * *", Params: map[string]string{"requested_by": owner}, History: []*pb.ScheduledTaskRun{{At: timestamppb.New(time.Now()), Outcome: "dispatch failed"}}}
	s := NewServer(RESTConfig{JWTValidator: v, Hearth: h, Bots: &memBots{recs: map[string]*pb.BotRecord{"worker": {Id: "worker", Owner: owner}}}, Routines: routineHistoryStore{tasks: []*pb.ScheduledTaskRecord{routine}}}, nil)
	r := httptest.NewRequest(http.MethodGet, "/v1/hearth/routine-history?owner=user:other", nil)
	w := httptest.NewRecorder()
	s.handleHearth(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous = %d", w.Code)
	}
	r.Header.Set("Authorization", "Bearer "+mintValidJWT(t, "owner"))
	w = httptest.NewRecorder()
	s.handleHearth(w, r)
	var rows []types.RoutineHistory
	if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil || w.Code != http.StatusOK || len(rows) != 2 {
		t.Fatalf("common history: %d %s %v", w.Code, w.Body.String(), err)
	}
	if rows[0].Source != "bot" || rows[1].Source != "hearth" || rows[0].History[0].Delivery != "unknown" || rows[0].Owner != owner || rows[1].Owner != owner || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("history: %+v", rows)
	}
	s.cfg.Routines = routineHistoryStore{err: errors.New("private database detail")}
	w = httptest.NewRecorder()
	s.handleHearth(w, r)
	if w.Code != http.StatusServiceUnavailable || strings.Contains(w.Body.String(), "private database detail") {
		t.Fatalf("failure leaked: %d %s", w.Code, w.Body.String())
	}
}
