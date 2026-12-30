package node

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	jwt "github.com/golang-jwt/jwt/v5"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/gateway"
	"github.com/jmylchreest/lobslaw/internal/hearth"
	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/memory/memorytest"
	"github.com/jmylchreest/lobslaw/internal/policy"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/auth"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func routineManagementServer(t *testing.T) (*Node, func(string, string, string, string) *httptest.ResponseRecorder) {
	t.Helper()
	n := scheduledContextNode(t, compute.NewMockProvider())
	memorytest.ActivateContracts(t, n.raft, 18)
	ctx := t.Context()
	for _, b := range []*pb.BotRecord{{Id: "fern", Owner: "user:alice", Enabled: true}, {Id: "pip", Owner: "user:alice", Enabled: true}, {Id: "foreign", Owner: "user:bob", Enabled: true}} {
		if _, err := n.botSvc.Put(ctx, b, 0); err != nil {
			t.Fatal(err)
		}
	}
	rec := routineFixture()
	rec.Name = "Morning"
	rec.SharedConversation = new(true)
	rec.WorkRestrictions = &pb.WorkRestrictions{LocalOnly: true}
	rec.History = []*pb.ScheduledTaskRun{{At: timestamppb.Now(), Outcome: "queued"}}
	raw, err := proto.Marshal(&pb.LogEntry{Id: rec.Id, Op: pb.LogOp_LOG_OP_PUT, Payload: &pb.LogEntry_ScheduledTask{ScheduledTask: rec}})
	if err != nil {
		t.Fatal(err)
	}
	if result, err := n.raft.ApplyOrForward(ctx, raw, time.Second); err != nil || result != nil {
		t.Fatalf("seed: %v %v", result, err)
	}
	validator, err := auth.NewValidator(auth.Config{AllowHS256: true, HS256Secret: "schedule-test-secret-at-least-thirty-two-bytes"})
	if err != nil {
		t.Fatal(err)
	}
	server := gateway.NewServer(gateway.RESTConfig{JWTValidator: validator, RequireAuth: true, Bots: n.botSvc, Routines: &routineAdapter{store: n.store, apply: n.raft.ApplyOrForward}, TeamsReady: func() bool { return true }}, nil)
	request := func(user, method, bot, body string) *httptest.ResponseRecorder {
		t.Helper()
		token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": user, "scope": "owner", "exp": time.Now().Add(time.Hour).Unix()}).SignedString([]byte("schedule-test-secret-at-least-thirty-two-bytes"))
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(method, "/v1/bots/"+bot+"/routines", strings.NewReader(body)).WithContext(ctx)
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		server.Handler().ServeHTTP(w, r)
		return w
	}
	return n, request
}

func TestScheduleManageHTTPRealStore(t *testing.T) {
	n, request := routineManagementServer(t)
	edit := `{"id":"routine","name":"Weekly bins","prompt":"Put the bins out","schedule":"CRON_TZ=Europe/London 0 9 * * 1","bot":"pip"}`
	for _, tc := range []struct {
		user, bot, body string
		status          int
	}{
		{"bob", "fern", edit, 403},
		{"alice", "foreign", edit, 403},
		{"alice", "fern", strings.Replace(edit, `"bot":"pip"`, `"bot":"foreign"`, 1), 403},
		{"alice", "fern", strings.Replace(edit, `0 9 * * 1`, `@every 1s`, 1), 400},
		{"alice", "fern", strings.Replace(edit, `"routine"`, `"missing"`, 1), 403},
	} {
		if got := request(tc.user, http.MethodPut, tc.bot, tc.body).Code; got != tc.status {
			t.Fatalf("refused edit %s/%s = %d, want %d", tc.user, tc.bot, got, tc.status)
		}
	}
	if got := request("alice", http.MethodPut, "fern", edit).Code; got != 204 {
		t.Fatalf("edit = %d, want 204", got)
	}
	saved, err := readRoutine(n.store)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := []string{saved.Name, saved.Owner, saved.Schedule, saved.Params["prompt"]}, []string{"Weekly bins", "bot:pip", "CRON_TZ=Europe/London 0 9 * * 1", "Put the bins out"}; !slices.Equal(got, want) {
		t.Fatalf("edited fields = %v, want %v", got, want)
	}
	if len(saved.History) != 1 || !saved.GetSharedConversation() || !saved.GetWorkRestrictions().GetLocalOnly() || saved.NextRun == nil {
		t.Fatalf("edit lost evidence or restrictions: %v", saved)
	}
	for _, tc := range []struct{ user, bot string }{{"bob", "pip"}, {"alice", "fern"}} {
		if got := request(tc.user, http.MethodDelete, tc.bot, `{"id":"routine"}`).Code; got != 403 {
			t.Fatalf("foreign delete = %d", got)
		}
	}
	if got := request("alice", http.MethodDelete, "pip", `{"id":"routine"}`).Code; got != 204 {
		t.Fatalf("delete = %d", got)
	}
	if _, err := n.store.Get(memory.BucketScheduledTasks, "routine"); err == nil {
		t.Fatal("deleted routine retained")
	}
}

func TestScheduleManageProtectedAndFailedWrites(t *testing.T) {
	n, request := routineManagementServer(t)
	edit := `{"id":"routine","name":"Weekly bins","prompt":"Put the bins out","schedule":"CRON_TZ=Europe/London 0 9 * * 1","bot":"pip"}`
	for _, rec := range []*pb.ScheduledTaskRecord{
		{Id: "empty"},
		{Id: "system", Owner: "bot:fern", HandlerRef: "memory:dream", Params: map[string]string{"requested_by": "user:alice"}},
		{Id: "transferred", Owner: "bot:fern", HandlerRef: "agent:turn", Params: map[string]string{"requested_by": "user:bob"}},
	} {
		raw, err := proto.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		if err := n.store.Put(memory.BucketScheduledTasks, rec.Id, raw); err != nil {
			t.Fatal(err)
		}
		for _, method := range []string{http.MethodPut, http.MethodDelete} {
			body := strings.Replace(edit, `"id":"routine"`, `"id":"`+rec.Id+`"`, 1)
			if got := request("alice", method, "fern", body).Code; got != http.StatusForbidden {
				t.Fatalf("protected %s %s = %d", rec.Id, method, got)
			}
		}
	}
	legacy, err := proto.Marshal(&pb.ScheduledTaskRecord{Id: "legacy", Owner: "bot:fern", HandlerRef: "agent:turn"})
	if err != nil {
		t.Fatal(err)
	}
	if err := n.store.Put(memory.BucketScheduledTasks, "legacy", legacy); err != nil {
		t.Fatal(err)
	}
	if got := request("alice", http.MethodDelete, "fern", `{"id":"legacy"}`).Code; got != http.StatusNoContent {
		t.Fatalf("caller-owned routine without a requester = %d", got)
	}
	if err := n.raft.Raft.Shutdown().Error(); err != nil {
		t.Fatal(err)
	}
	if got := request("alice", http.MethodPut, "fern", edit).Code; got != http.StatusServiceUnavailable {
		t.Fatalf("stopped writer = %d", got)
	}
	lastBody := request("alice", http.MethodPut, "fern", edit).Body.String()
	if strings.Contains(lastBody, "raft") || !strings.Contains(lastBody, "Could not change this schedule") {
		t.Fatalf("storage failure leaked: %s", lastBody)
	}
}

func TestChatScheduleUsesSavedWorkspaceTimezone(t *testing.T) {
	provider := compute.NewMockProvider()
	n := scheduledContextNode(t, provider)
	n.cfg.DataDir = t.TempDir()
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	n.cfg.MemoryKey = key
	n.userPrefsSvc = memory.NewUserPrefsService(n.raft, n.store)
	n.hearth, err = n.openHearth(nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := n.botSvc.Put(t.Context(), &pb.BotRecord{Id: "fern", Owner: "user:alice", Enabled: true}, 0); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	n.hearth.Serve(w, httptest.NewRequest(http.MethodPost, "/v1/hearth/settings", strings.NewReader(`{"timezone":"Europe/London"}`)).WithContext(t.Context()), "user:alice")
	if w.Code != 200 {
		t.Fatalf("save settings: %d %s", w.Code, w.Body)
	}
	if got := n.resolveUserTimezone("alice"); got != "Europe/London" {
		t.Fatalf("saved time zone = %s", got)
	}
	n.cfg.Identity.Aliases = map[string]string{"browser-alice": "alice"}
	if got := n.resolveUserTimezone("browser-alice"); got != "Europe/London" {
		t.Fatalf("aliased time zone = %s", got)
	}
	if got := n.resolveUserTimezone("bob"); got != "UTC" {
		t.Fatalf("foreign time zone = %s", got)
	}
	n.hearth = nil
	engine := policy.NewEngine(n.store, n.log)
	engine.SetDefaults([]types.PolicyRule{{ID: "allow", Subject: "*", Action: "tool:exec", Resource: "*", Effect: types.EffectAllow}})
	executor := compute.NewExecutor(n.toolRegistry, engine, nil, compute.ExecutorConfig{}, n.log)
	executor.SetBuiltins(n.builtinsRegistry)
	for _, tc := range []struct{ zone, want string }{{"", "Europe/London"}, {"America/New_York", "America/New_York"}} {
		args, _ := json.Marshal(map[string]string{"name": "Bins", "when": "0 9 * * 1", "prompt": "Put the bins out", "timezone": tc.zone})
		provider := compute.NewMockProvider(compute.MockResponse{ToolCalls: []compute.ToolCall{{ID: "create", Name: "schedule_create", Arguments: string(args)}}}, compute.MockResponse{Content: "Scheduled."})
		agent, err := compute.NewAgent(compute.AgentConfig{Provider: provider, Registry: n.toolRegistry, Executor: executor, Bots: botResolverOrNil(n.botSvc), TimezoneResolver: n.resolveUserTimezone})
		if err != nil {
			t.Fatal(err)
		}
		response, err := agent.Run(t.Context(), turn.Request{BotID: "fern", Principal: identity.Bot("fern"), Claims: &types.Claims{UserID: "alice"}, Channel: "bot", ChannelID: "fern", Message: "Every Monday at 09:00, remind me to put the bins out"})
		if err != nil || response.NeedsConfirmation {
			t.Fatalf("chat: %+v %v", response, err)
		}
		tasks, err := (&routineAdapter{store: n.store}).TasksForOwner("bot:fern")
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, task := range tasks {
			if task.Schedule == "CRON_TZ="+tc.want+" 0 9 * * 1" {
				found = true
			}
		}
		if !found {
			t.Fatalf("chat did not store a schedule in %s: %v", tc.want, tasks)
		}
	}
	t.Run("empty and unreadable workspace fallbacks", func(t *testing.T) {
		if err := n.userPrefsSvc.Put(t.Context(), &pb.UserPreferences{UserId: "bob", Timezone: "Asia/Tokyo"}); err != nil {
			t.Fatal(err)
		}
		store := hearthStore{store: n.store, raft: n.raft, key: n.cfg.MemoryKey}
		if err := store.Save(t.Context(), "user:bob", hearth.WorkspaceRecord{Data: []byte(`{"prefs":{"timezone":""}}`)}); err != nil {
			t.Fatal(err)
		}
		if got := n.resolveUserTimezone("bob"); got != "Asia/Tokyo" {
			t.Fatalf("empty workspace lost user preference: %s", got)
		}
		if err := n.store.Put(memory.BucketIntegrationSettings, hearthRecordID("user:alice"), []byte{0xff}); err != nil {
			t.Fatal(err)
		}
		if got := n.resolveUserTimezone("alice"); got != "UTC" {
			t.Fatalf("unreadable workspace fallback = %s", got)
		}
	})
}
