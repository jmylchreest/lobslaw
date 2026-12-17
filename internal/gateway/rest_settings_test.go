package gateway

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/policy"
	"github.com/jmylchreest/lobslaw/internal/settings"
	"github.com/jmylchreest/lobslaw/pkg/config"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type settingsMem struct {
	mu      sync.Mutex
	rec     memory.ClusterSettings
	saves   int
	saveErr error
}

func (m *settingsMem) Load() (memory.ClusterSettings, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return memory.ClusterSettings{Revision: m.rec.Revision, Values: maps.Clone(m.rec.Values)}, nil
}

func (m *settingsMem) Save(_ context.Context, next memory.ClusterSettings) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.saveErr != nil {
		return m.saveErr
	}
	m.rec = memory.ClusterSettings{Revision: next.Revision + 1, Values: next.Values}
	m.saves++
	return nil
}

type settingsAudit struct {
	mu      sync.Mutex
	entries []types.AuditEntry
}

func (a *settingsAudit) append(_ context.Context, e types.AuditEntry) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.entries = append(a.entries, e)
	return nil
}

type settingsRig struct {
	srv   *Server
	store *settingsMem
	audit *settingsAudit
}

func newSettingsRig(t *testing.T) *settingsRig {
	t.Helper()
	file := &config.Config{Compute: config.ComputeConfig{Limits: config.LimitsConfig{MaxToolCallsPerTurn: 20}}}
	store := &settingsMem{rec: memory.ClusterSettings{Values: map[string]memory.ClusterSetting{}}}
	audit := &settingsAudit{}
	admin := &settings.Admin{
		File: file, Live: settings.NewLive(file.Compute, store, nil), Store: store, Audit: audit.append,
		Authorize: func(_ context.Context, c *types.Claims, action, resource string) (policy.Decision, error) {
			if action == settings.ActionWrite && strings.HasPrefix(resource, settings.ResourcePrefix) && slices.Contains(c.Roles, "operator") {
				return policy.Decision{Effect: types.EffectAllow, RuleID: "default-operator-settings-write"}, nil
			}
			return policy.Decision{Effect: types.EffectDeny}, nil
		},
	}
	users := append(enrolledAlice(), config.UserConfig{ID: "bob", Channels: []config.UserChannelAddrConfig{{Type: ChannelREST, Address: "bob@idp"}}})
	users[0].Roles = []string{"operator"}
	srv := NewServer(RESTConfig{JWTValidator: webAuthValidator(t), Users: users, RequireAuth: true, Settings: admin}, &captureRunner{})
	for _, user := range []string{"alice", "bob"} {
		if err := srv.logins.put(&loginSession{ID: user, UserID: user, ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	return &settingsRig{srv: srv, store: store, audit: audit}
}

// do sends a same-origin request as the named signed-in user, or anonymously when user is empty.
func (r *settingsRig) do(method, path, user, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "http://console"+path, strings.NewReader(body))
	if user != "" {
		req.AddCookie(&http.Cookie{Name: LoginCookieName, Value: user})
		req.Header.Set("Origin", "http://console")
	}
	w := httptest.NewRecorder()
	r.srv.handleSettings(w, req)
	return w
}

const (
	settingsKeyPath  = "/v1/settings/" + settings.KeyMaxToolCalls
	settingsPutBody  = `{"value":7,"revision":0}`
	settingsDelQuery = "?revision=0"
)

func TestSettingsRoutesRefuseNonOperatorsAndAnonymousCallers(t *testing.T) {
	t.Parallel()
	rig := newSettingsRig(t)
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodPut, settingsKeyPath, settingsPutBody},
		{http.MethodDelete, settingsKeyPath + settingsDelQuery, ""},
	} {
		if w := rig.do(tc.method, tc.path, "bob", tc.body); w.Code != http.StatusForbidden {
			t.Errorf("non-operator %s: %d %s", tc.method, w.Code, w.Body)
		}
	}
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodGet, "/v1/settings", ""},
		{http.MethodPut, settingsKeyPath, settingsPutBody},
		{http.MethodDelete, settingsKeyPath + settingsDelQuery, ""},
	} {
		if w := rig.do(tc.method, tc.path, "", tc.body); w.Code != http.StatusUnauthorized {
			t.Errorf("anonymous %s %s: %d %s", tc.method, tc.path, w.Code, w.Body)
		}
	}
	if rig.store.saves != 0 {
		t.Fatal("a refused caller wrote")
	}
	if len(rig.audit.entries) != 2 {
		t.Fatalf("%d audit entries, want the two refusals", len(rig.audit.entries))
	}
}

func TestAnyEnrolledUserMayReadButOnlyTheOperatorSeesCanWrite(t *testing.T) {
	t.Parallel()
	rig := newSettingsRig(t)
	for user, want := range map[string]bool{"alice": true, "bob": false} {
		w := rig.do(http.MethodGet, "/v1/settings", user, "")
		var view settings.View
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &view) != nil || view.CanWrite != want || len(view.Rows) < 100 {
			t.Fatalf("%s: %d can_write=%v rows=%d", user, w.Code, view.CanWrite, len(view.Rows))
		}
	}
}

func TestOnlyAWriterSeesTierThreeValues(t *testing.T) {
	t.Parallel()
	rig := newSettingsRig(t)
	rig.srv.cfg.Settings.(*settings.Admin).File.Cluster.ListenAddr = "10.9.8.7:7443"
	for user, want := range map[string]bool{"alice": true, "bob": false} {
		w := rig.do(http.MethodGet, "/v1/settings", user, "")
		if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "10.9.8.7") != want {
			t.Errorf("%s: %d, sees the listen address = %v, want %v", user, w.Code, !want, want)
		}
		if !strings.Contains(w.Body.String(), `"cluster.listen_addr"`) {
			t.Errorf("%s: the key is listed for everyone", user)
		}
	}
}

func TestAJunkKeyIs400AndNeverAudited(t *testing.T) {
	t.Parallel()
	rig := newSettingsRig(t)
	for _, user := range []string{"alice", "bob"} {
		for _, path := range []string{"/v1/settings/not.a.key", "/v1/settings/UPPER", "/v1/settings/a%0Ab", "/v1/settings/a%20b"} {
			if w := rig.do(http.MethodPut, path, user, settingsPutBody); w.Code != http.StatusBadRequest {
				t.Errorf("%s PUT %s: %d %s", user, path, w.Code, w.Body)
			}
			if w := rig.do(http.MethodDelete, path+settingsDelQuery, user, ""); w.Code != http.StatusBadRequest {
				t.Errorf("%s DELETE %s: %d %s", user, path, w.Code, w.Body)
			}
		}
	}
	if len(rig.audit.entries) != 0 {
		t.Fatalf("junk keys wrote %d audit entries", len(rig.audit.entries))
	}
}

func TestANodeWithNoAuditSinkServesSettings503(t *testing.T) {
	t.Parallel()
	rig := newSettingsRig(t)
	rig.srv.cfg.Settings.(*settings.Admin).Ready = func() bool { return false }
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodGet, "/v1/settings", ""},
		{http.MethodPut, settingsKeyPath, settingsPutBody},
		{http.MethodDelete, settingsKeyPath + settingsDelQuery, ""},
	} {
		if w := rig.do(tc.method, tc.path, "alice", tc.body); w.Code != http.StatusServiceUnavailable {
			t.Errorf("%s: %d %s", tc.method, w.Code, w.Body)
		}
	}
	if rig.store.saves != 0 {
		t.Fatal("a node with no audit sink wrote")
	}
}

func TestSettingsWritesRefuseCrossSiteCookieRequests(t *testing.T) {
	t.Parallel()
	rig := newSettingsRig(t)
	for _, origin := range []string{"", "http://elsewhere"} {
		for _, tc := range []struct{ method, path, body string }{
			{http.MethodPut, settingsKeyPath, settingsPutBody},
			{http.MethodDelete, settingsKeyPath + settingsDelQuery, ""},
		} {
			req := httptest.NewRequest(tc.method, "http://console"+tc.path, strings.NewReader(tc.body))
			req.AddCookie(&http.Cookie{Name: LoginCookieName, Value: "alice"})
			if origin != "" {
				req.Header.Set("Origin", origin)
			}
			w := httptest.NewRecorder()
			rig.srv.handleSettings(w, req)
			if w.Code != http.StatusForbidden {
				t.Errorf("%s with origin %q: %d %s", tc.method, origin, w.Code, w.Body)
			}
		}
	}
	if rig.store.saves != 0 || len(rig.audit.entries) != 0 {
		t.Fatal("a cross-site request reached the store")
	}
}

func TestSettingsWriteSucceedsForTheOperatorAndIsAudited(t *testing.T) {
	t.Parallel()
	rig := newSettingsRig(t)
	w := rig.do(http.MethodPut, settingsKeyPath, "alice", settingsPutBody)
	var change settings.Change
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &change) != nil || change.Revision != 1 || change.Before != 20 || change.After != 7 {
		t.Fatalf("put: %d %s", w.Code, w.Body)
	}
	w = rig.do(http.MethodDelete, settingsKeyPath+"?revision=1", "alice", "")
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &change) != nil || change.Revision != 2 || change.After != 20 {
		t.Fatalf("delete: %d %s", w.Code, w.Body)
	}
	if len(rig.audit.entries) != 4 || rig.audit.entries[1].Action != settings.AuditSet || rig.audit.entries[3].Action != settings.AuditClear {
		t.Fatalf("audit = %+v", rig.audit.entries)
	}
}

func TestSettingsRefusalsAreDefiniteStatuses(t *testing.T) {
	t.Parallel()
	rig := newSettingsRig(t)
	if w := rig.do(http.MethodPut, settingsKeyPath, "alice", settingsPutBody); w.Code != http.StatusOK {
		t.Fatalf("seed: %d", w.Code)
	}
	for name, tc := range map[string]struct {
		method, path, body string
		want               int
	}{
		"tier 3 key":                    {http.MethodPut, "/v1/settings/cluster.data_dir", `{"value":1,"revision":1}`, http.StatusBadRequest},
		"secret key":                    {http.MethodPut, "/v1/settings/auth.jwt_secret_ref", `{"value":1,"revision":1}`, http.StatusBadRequest},
		"above the bound":               {http.MethodPut, settingsKeyPath, `{"value":501,"revision":1}`, http.StatusBadRequest},
		"zero":                          {http.MethodPut, settingsKeyPath, `{"value":0,"revision":1}`, http.StatusBadRequest},
		"stale revision":                {http.MethodPut, settingsKeyPath, `{"value":9,"revision":0}`, http.StatusConflict},
		"stale clear":                   {http.MethodDelete, settingsKeyPath + "?revision=0", "", http.StatusConflict},
		"missing value":                 {http.MethodPut, settingsKeyPath, `{"revision":1}`, http.StatusBadRequest},
		"missing revision":              {http.MethodPut, settingsKeyPath, `{"value":9}`, http.StatusBadRequest},
		"fractional value":              {http.MethodPut, settingsKeyPath, `{"value":9.5,"revision":1}`, http.StatusBadRequest},
		"not json":                      {http.MethodPut, settingsKeyPath, `nope`, http.StatusBadRequest},
		"clear without rev":             {http.MethodDelete, settingsKeyPath, "", http.StatusBadRequest},
		"clear tier 3":                  {http.MethodDelete, "/v1/settings/cluster.data_dir?revision=1", "", http.StatusBadRequest},
		"clear with no stored override": {http.MethodDelete, "/v1/settings/compute.max_recall?revision=1", "", http.StatusNotFound},
		"post":                          {http.MethodPost, settingsKeyPath, settingsPutBody, http.StatusMethodNotAllowed},
		"put the collection":            {http.MethodPut, "/v1/settings", settingsPutBody, http.StatusMethodNotAllowed},
	} {
		if w := rig.do(tc.method, tc.path, "alice", tc.body); w.Code != tc.want {
			t.Errorf("%s: %d %s, want %d", name, w.Code, w.Body, tc.want)
		}
	}
	if rig.store.saves != 1 {
		t.Fatalf("%d saves; only the seed should have written", rig.store.saves)
	}
}

func TestSettingsSaveFailuresAreRetryableOnlyWhenTheClusterIsNotReady(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		err  error
		want int
	}{
		"election":       {memory.ErrNoLeader, http.StatusServiceUnavailable},
		"unreachable":    {memory.ErrForwardUnavailable, http.StatusServiceUnavailable},
		"leader refused": {memory.ErrForwardRejected, http.StatusUnprocessableEntity},
		"conflict":       {memory.ErrClaimConflict, http.StatusConflict},
		"other":          {context.DeadlineExceeded, http.StatusInternalServerError},
	} {
		rig := newSettingsRig(t)
		rig.store.saveErr = tc.err
		if w := rig.do(http.MethodPut, settingsKeyPath, "alice", settingsPutBody); w.Code != tc.want {
			t.Errorf("%s: %d %s, want %d", name, w.Code, w.Body, tc.want)
		}
	}
}

func TestSettingsRoutesAre503WhereTheNodeHostsNone(t *testing.T) {
	t.Parallel()
	rig := newSettingsRig(t)
	rig.srv.cfg.Settings = nil
	if w := rig.do(http.MethodGet, "/v1/settings", "alice", ""); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}
