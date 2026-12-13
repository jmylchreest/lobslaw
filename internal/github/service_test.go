package github

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/oauth"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type testCredentials struct {
	mu      sync.Mutex
	records map[string]*memory.PlaintextCredential
}

// Get returns the credential owned by the current test user.
func (v *testCredentials) Get(ctx context.Context, _, key string) (*memory.PlaintextCredential, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	id, _ := turn.IdentityFrom(ctx)
	p := v.records[key]
	if p == nil || p.Owner != string(id.Principal) {
		return nil, types.ErrNotFound
	}
	copy := *p
	return &copy, nil
}

// Put stores a credential for the current test user.
func (v *testCredentials) Put(ctx context.Context, p *memory.PlaintextCredential) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	id, _ := turn.IdentityFrom(ctx)
	copy := *p
	copy.Owner = string(id.Principal)
	v.records[p.Subject] = &copy
	return nil
}

// Delete removes a credential owned by the current test user.
func (v *testCredentials) Delete(ctx context.Context, _, key string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	id, _ := turn.IdentityFrom(ctx)
	if p := v.records[key]; p != nil && p.Owner != string(id.Principal) {
		return types.ErrNotFound
	}
	delete(v.records, key)
	return nil
}

// Issue returns a valid test credential, refreshing it when necessary.
func (v *testCredentials) Issue(ctx context.Context, provider, key string, refresh memory.TokenRefresher) (*memory.SkillIssue, error) {
	p, err := v.Get(ctx, provider, key)
	if err != nil {
		return nil, err
	}
	if !p.ExpiresAt.After(time.Now()) {
		access, rotated, seconds, _, err := refresh(ctx, p.RefreshToken)
		if err != nil {
			return nil, err
		}
		p.AccessToken, p.RefreshToken, p.ExpiresAt = access, rotated, time.Now().Add(time.Duration(seconds)*time.Second)
		if err := v.Put(ctx, p); err != nil {
			return nil, err
		}
	}
	return &memory.SkillIssue{AccessToken: p.AccessToken, ExpiresAt: p.ExpiresAt}, nil
}

func fixture(t *testing.T, handler http.HandlerFunc) (*Service, context.Context, *testCredentials) {
	t.Helper()
	server := httptest.NewTestServer(t, handler)
	vault := &testCredentials{records: make(map[string]*memory.PlaintextCredential)}
	svc, err := New(Config{ClientID: "Iv1.test", APIBaseURL: "https://api.github.com", Client: server.Client(), Credentials: vault})
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
		defer cancel()
		if err := svc.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	ctx := turn.WithIdentity(t.Context(), turn.Identity{Principal: identity.User("alice"), UserID: "alice"})
	return svc, ctx, vault
}

func seed(ctx context.Context, t *testing.T, v *testCredentials, expiry time.Time) string {
	t.Helper()
	ctx, key, err := credentialContext(ctx)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(Status{Connected: true, Login: "alice"})
	if err := v.Put(ctx, &memory.PlaintextCredential{Provider: "github", Subject: key, AccessToken: "access-secret", RefreshToken: "refresh-secret", ExpiresAt: expiry, Scopes: []string{credentialScope}, ConnectorData: data}); err != nil {
		t.Fatal(err)
	}
	return key
}

func writeJSON(w http.ResponseWriter, value string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(value))
}

// TestBegin checks device authorisation outcomes and saved connection status.
func TestBegin(t *testing.T) {
	for _, tc := range []struct {
		name, response, message string
		connected               bool
	}{
		{"success", `{"access_token":"access-secret","refresh_token":"refresh-secret","expires_in":28800,"token_type":"bearer"}`, "Connected GitHub account: alice-gh.", true},
		{"denied", `{"error":"access_denied","error_description":"access-secret refresh-secret"}`, "denied", false},
		{"expired", `{"error":"expired_token","error_description":"access-secret refresh-secret"}`, "expired", false},
		{"unsafe-error", `{"error":"access-secret","error_description":"refresh-secret"}`, "failed", false},
		{"incomplete", `{"access_token":"access-secret","expires_in":28800,"token_type":"bearer"}`, "incomplete", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				svc, ctx, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
					if r.Header.Get("Accept") == "" || r.Header.Get("X-GitHub-Api-Version") != APIVersion {
						t.Error("missing provider headers")
					}
					switch r.URL.Path {
					case "/login/device/code":
						if err := r.ParseForm(); err != nil {
							t.Error(err)
						}
						if r.Form.Get("scope") != "" || r.Form.Get("client_secret") != "" {
							t.Error("GitHub App must not request OAuth scopes or send a device-flow secret")
						}
						writeJSON(w, `{"device_code":"device-secret","user_code":"ABCD-EFGH","verification_uri":"https://github.com/login/device","expires_in":900,"interval":1}`)
					case "/login/oauth/access_token":
						writeJSON(w, tc.response)
					case "/user":
						writeJSON(w, `{"login":"alice-gh"}`)
					default:
						t.Error("unexpected request")
						w.WriteHeader(http.StatusNotFound)
					}
				})
				notices := make(chan string, 1)
				info, err := svc.Begin(ctx, func(message string) { notices <- message })
				if err != nil || info.Code != "ABCD-EFGH" || info.URL != "https://github.com/login/device" {
					t.Fatalf("start: %+v %v", info, err)
				}
				select {
				case message := <-notices:
					if !strings.Contains(message, tc.message) || strings.Contains(message, "secret") {
						t.Fatalf("unsafe or wrong notice: %s", message)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("no authorisation result")
				}
				status, err := svc.Status(ctx)
				if err != nil || status.Connected != tc.connected || status.WriteAccess != tc.connected || status.Pending {
					t.Fatalf("status: %+v %v", status, err)
				}
				wantFlow := map[string]FlowState{"success": FlowConnected, "denied": FlowDenied, "expired": FlowExpired, "unsafe-error": FlowFailed, "incomplete": FlowFailed}[tc.name]
				if status.Flow != wantFlow {
					t.Fatalf("flow: got %q, want %q", status.Flow, wantFlow)
				}
				if tc.connected && status.Login != "alice-gh" {
					t.Fatal("wrong account")
				}
			})
		})
	}
}

// TestBeginRejectsUnsafeResponses checks rejection of incomplete or unsafe device authorisation responses.
func TestBeginRejectsUnsafeResponses(t *testing.T) {
	for _, body := range []string{
		`{"access_token":"access-secret"}`,
		`{"device_code":"device-secret","user_code":"code","verification_uri":"https://evil.example/device","expires_in":900}`,
		`{"device_code":"device-secret","user_code":"code","verification_uri":"https://github.com/login/device","expires_in":999999}`,
	} {
		t.Run(body, func(t *testing.T) {
			svc, ctx, _ := fixture(t, func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, body) })
			if _, err := svc.Begin(ctx, nil); err == nil || strings.Contains(err.Error(), "secret") {
				t.Fatalf("unsafe response: %v", err)
			}
		})
	}
}

// TestBeginExpiresWithoutProviderGrant checks that local expiry stops pending authorisation.
func TestBeginExpiresWithoutProviderGrant(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		svc, ctx, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/login/device/code" {
				writeJSON(w, `{"device_code":"device-secret","user_code":"code","verification_uri":"https://github.com/login/device","expires_in":1,"interval":10}`)
			} else {
				t.Error("expired flow polled provider")
			}
		})
		notices := make(chan string, 1)
		if _, err := svc.Begin(ctx, func(s string) { notices <- s }); err != nil {
			t.Fatal(err)
		}
		select {
		case message := <-notices:
			if !strings.Contains(message, "expired") {
				t.Fatal(message)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("local expiry did not end polling")
		}
		status, err := svc.Status(ctx)
		if err != nil || status.Pending || status.Flow != FlowExpired {
			t.Fatalf("expiry status: %+v %v", status, err)
		}
		synctest.Sleep(flowResultTTL)
		if status, err := svc.Status(ctx); err != nil || status.Flow != "" {
			t.Fatalf("old flow result retained: %+v %v", status, err)
		}

	})
}

// TestStatusAndDisconnect checks that connection status and removal stay scoped to each user.
func TestStatusAndDisconnect(t *testing.T) {
	svc, alice, v := fixture(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected HTTP call") })
	seed(alice, t, v, time.Now().Add(time.Hour))
	bob := turn.WithIdentity(t.Context(), turn.Identity{Principal: identity.User("bob")})
	if status, err := svc.Status(bob); err != nil || status.Connected {
		t.Fatalf("cross-user status: %+v %v", status, err)
	}
	if _, err := svc.Repos(bob); err == nil || !strings.Contains(err.Error(), "connect with /github connect") {
		t.Fatalf("cross-user token: %v", err)
	}
	if err := svc.Disconnect(bob); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.token(alice); err != nil {
		t.Fatal("Bob removed Alice's credential")
	}
	if err := svc.Disconnect(alice); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.token(alice); err == nil {
		t.Fatal("disconnected token issued")
	}
}

// TestDisconnectFencesPendingConnection checks that pending authorisation cannot restore disconnected credentials.
func TestDisconnectFencesPendingConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started, release := make(chan struct{}), make(chan struct{})
		var once sync.Once
		svc, ctx, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/login/device/code":
				writeJSON(w, `{"device_code":"device-secret","user_code":"code","verification_uri":"https://github.com/login/device","expires_in":900,"interval":1}`)
			case "/login/oauth/access_token":
				once.Do(func() { close(started) })
				<-release
				writeJSON(w, `{"access_token":"access-secret","refresh_token":"refresh-secret","expires_in":28800,"token_type":"bearer"}`)
			default:
				writeJSON(w, `{"login":"alice-gh"}`)
			}
		})
		if _, err := svc.Begin(ctx, nil); err != nil {
			t.Fatal(err)
		}
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("poll did not start")
		}
		if err := svc.Disconnect(ctx); err != nil {
			t.Fatal(err)
		}
		close(release)
		if err := svc.Close(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.token(ctx); err == nil {
			t.Fatal("pending flow resurrected disconnected credential")
		}

	})
}

type blockingCredentials struct {
	*testCredentials
	started     chan struct{}
	release     chan struct{}
	blockDelete bool
}

// Put can wait for a slow apply without blocking credential reads.
func (v *blockingCredentials) Put(ctx context.Context, p *memory.PlaintextCredential) error {
	if !v.blockDelete {
		close(v.started)
		<-v.release
	}
	return v.testCredentials.Put(ctx, p)
}

// Delete can wait for a slow apply without blocking credential reads.
func (v *blockingCredentials) Delete(ctx context.Context, provider, key string) error {
	if v.blockDelete {
		close(v.started)
		<-v.release
	}
	return v.testCredentials.Delete(ctx, provider, key)
}

func startSlowCompletion(ctx context.Context, t *testing.T, svc *Service) <-chan FlowState {
	t.Helper()
	ctx, key, err := managementContext(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(ctx)
	t.Cleanup(cancel)
	f := &pendingFlow{cancel: cancel, state: FlowPending, expires: time.Now().Add(maxFlowLifetime)}
	svc.mu.Lock()
	svc.flows[key] = f
	svc.mu.Unlock()
	done := make(chan FlowState, 1)
	go func() {
		_, state := svc.complete(ctx, key, f, &oauth.TokenResponse{
			AccessToken: "access-secret", RefreshToken: "refresh-secret", ExpiresIn: 28800, TokenType: "bearer",
		})
		done <- state
	}()
	return done
}

// TestSlowCredentialWritesDoNotBlockOtherOwners checks both credential write paths.
func TestSlowCredentialWritesDoNotBlockOtherOwners(t *testing.T) {
	for _, operation := range []string{"put", "delete"} {
		t.Run(operation, func(t *testing.T) {
			svc, alice, vault := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(w, `{"login":"alice-gh"}`)
			})
			blocked := &blockingCredentials{testCredentials: vault, started: make(chan struct{}), release: make(chan struct{}), blockDelete: operation == "delete"}
			svc.cfg.Credentials = blocked
			var release sync.Once
			unblock := func() { release.Do(func() { close(blocked.release) }) }
			t.Cleanup(unblock)
			done := make(chan struct{})
			if operation == "put" {
				completed := startSlowCompletion(alice, t, svc)
				go func() { <-completed; close(done) }()
			} else {
				go func() {
					if err := svc.Disconnect(alice); err != nil {
						t.Error(err)
					}
					close(done)
				}()
			}
			select {
			case <-blocked.started:
			case <-time.After(5 * time.Second):
				t.Fatal("credential write did not start")
			}
			bob := turn.WithIdentity(t.Context(), turn.Identity{Principal: identity.User("bob")})
			statusDone := make(chan struct{})
			go func() {
				if status, err := svc.Status(bob); err != nil || status.Connected || status.Pending {
					t.Errorf("other owner's status: %+v %v", status, err)
				}
				close(statusDone)
			}()
			select {
			case <-statusDone:
			case <-time.After(time.Second):
				t.Error("other owner's status blocked by credential write")
			}
			unblock()
			<-done
			<-statusDone
		})
	}
}

// TestDisconnectDuringCredentialPut checks deletion follows an in-flight completion.
func TestDisconnectDuringCredentialPut(t *testing.T) {
	svc, ctx, vault := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, `{"login":"alice-gh"}`)
	})
	blocked := &blockingCredentials{testCredentials: vault, started: make(chan struct{}), release: make(chan struct{})}
	svc.cfg.Credentials = blocked
	var release sync.Once
	unblock := func() { release.Do(func() { close(blocked.release) }) }
	t.Cleanup(unblock)
	completed := startSlowCompletion(ctx, t, svc)
	select {
	case <-blocked.started:
	case <-time.After(5 * time.Second):
		t.Fatal("credential write did not start")
	}
	disconnected := make(chan error, 1)
	go func() { disconnected <- svc.Disconnect(ctx) }()
	select {
	case err := <-disconnected:
		t.Fatalf("disconnect returned before the credential write: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	unblock()
	if state := <-completed; state != FlowConnected {
		t.Fatalf("completion: %s", state)
	}
	if err := <-disconnected; err != nil {
		t.Fatal(err)
	}
	if status, err := svc.Status(ctx); err != nil || status.Connected || status.Pending || status.Flow != "" {
		t.Fatalf("disconnected status: %+v %v", status, err)
	}
	if _, err := svc.token(ctx); err == nil {
		t.Fatal("slow completion restored disconnected credentials")
	}
	svc.mu.Lock()
	defer svc.mu.Unlock()
	if len(svc.owners) != 0 {
		t.Fatal("owner locks retained after credential writes")
	}
}

// TestTokenRefresh checks refreshed credentials and persisted token rotation.
func TestTokenRefresh(t *testing.T) {
	for _, secret := range []string{"", "client-secret"} {
		t.Run(secret, func(t *testing.T) {
			refreshed := false
			svc, ctx, v := fixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/login/oauth/access_token" {
					t.Error("unexpected request")
				}
				if err := r.ParseForm(); err != nil {
					t.Error(err)
				}
				if r.Form.Get("refresh_token") != "refresh-secret" || r.Form.Get("grant_type") != "refresh_token" || r.Form.Get("client_secret") != secret {
					t.Error("wrong refresh request")
				}
				refreshed = true
				writeJSON(w, `{"access_token":"fresh-access","refresh_token":"rotated-refresh","expires_in":28800,"token_type":"bearer"}`)
			})
			svc.cfg.ClientSecret = secret
			key := seed(ctx, t, v, time.Now().Add(-time.Hour))
			token, err := svc.token(ctx)
			if err != nil || token != "fresh-access" || !refreshed {
				t.Fatalf("refresh: %v", err)
			}
			p, err := v.Get(ctx, "github", key)
			if err != nil || p.RefreshToken != "rotated-refresh" {
				t.Fatal("rotation not persisted")
			}
		})
	}
}

// TestRefreshErrorsDoNotExposeTokens checks that refresh failures return safe reconnect guidance.
func TestRefreshErrorsDoNotExposeTokens(t *testing.T) {
	svc, ctx, v := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		writeJSON(w, `{"error":"access-secret","error_description":"refresh-secret"}`)
	})
	seed(ctx, t, v, time.Now().Add(-time.Hour))
	if _, err := svc.token(ctx); err == nil || strings.Contains(err.Error(), "secret") || !strings.Contains(err.Error(), "/github connect") {
		t.Fatalf("unsafe refresh error: %v", err)
	}
}

// TestBotUsesOnlyItsHumanOwnersCredential checks bot ownership and private conversation requirements.
func TestBotUsesOnlyItsHumanOwnersCredential(t *testing.T) {
	svc, ctx, v := fixture(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected request") })
	seed(ctx, t, v, time.Now().Add(time.Hour))
	for _, owner := range []identity.Principal{identity.User("alice"), identity.User("bob"), "", identity.Bot("other")} {
		id := turn.Identity{Principal: identity.Bot("hob"), BotID: "hob", BotOwner: owner}
		botCtx := turn.WithIdentity(t.Context(), id)
		_, err := svc.token(botCtx)
		if (err == nil) != (owner == identity.User("alice")) {
			t.Fatalf("wrong owner access for %s", owner)
		}
		if _, err := svc.Begin(botCtx, nil); err == nil {
			t.Fatal("bot started account setup")
		}
	}
	shared := turn.WithIdentity(ctx, turn.Identity{Principal: identity.User("alice"), Shared: true})
	if _, err := svc.token(shared); err == nil {
		t.Fatal("private credentials used in shared chat")
	}
	if _, _, err := credentialContext(context.Background()); err == nil {
		t.Fatal("anonymous identity accepted")
	}
}

type errorTransport struct{}

// RoundTrip sends a request with the required GitHub API headers.
func (errorTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("access-secret refresh-secret")
}

// TestTransportErrorsDoNotExposeTokens checks that transport failures cannot expose credentials.
func TestTransportErrorsDoNotExposeTokens(t *testing.T) {
	svc, ctx, _ := fixture(t, func(http.ResponseWriter, *http.Request) {})
	svc.client.Transport = errorTransport{}
	if _, err := svc.readJSON(ctx, "/user", "access-secret", new(any)); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatalf("unsafe transport error: %v", err)
	}
}
