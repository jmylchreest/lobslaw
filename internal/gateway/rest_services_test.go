package gateway

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/config"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

const serviceTestToken = "test-service-token-with-at-least-thirty-two-bytes"

func serviceTestConfig() config.GatewayService {
	return config.GatewayService{Config: config.GatewayServiceConfig{Name: "ops-runner", MayPost: []string{"worker"}, Kinds: []string{"fyi", "task"}}, TokenHash: sha256.Sum256([]byte(serviceTestToken))}
}

func serviceTestServer(t *testing.T) (*Server, chan *pb.BotInboxItem) {
	t.Helper()
	items := make(chan *pb.BotInboxItem, servicePostLimit+2)
	srv := NewServer(RESTConfig{Services: []config.GatewayService{serviceTestConfig()}, JWTValidator: webAuthValidator(t), RequireAuth: true, Users: enrolledAlice(), Bots: stubBots{rec: &pb.BotRecord{Id: "worker", Owner: "user:alice", Enabled: true}}, Inbox: captureTaskInbox{posted: items}, Logger: slog.New(slog.DiscardHandler)}, nil)
	return srv, items
}

func serviceRequest(handler http.Handler, method, path, token, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+token)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func TestServiceInboxPostAttribution(t *testing.T) {
	t.Parallel()
	srv, items := serviceTestServer(t)
	out := serviceRequest(srv.Handler(), "POST", "/v1/bots/worker/inbox", serviceTestToken, `{"kind":"fyi","body":"Upgrade planned","sender":"operator","requested_by":"user:alice","roles":["operator"],"scope":"owner"}`)
	if out.Code != http.StatusCreated {
		t.Fatalf("post: %d %s", out.Code, out.Body.String())
	}
	var receipt inboxItemJSON
	if err := json.Unmarshal(out.Body.Bytes(), &receipt); err != nil || receipt.Sender != "service:ops-runner" || receipt.RequestedBy != receipt.Sender {
		t.Fatalf("post receipt lost service attribution: %s (%v)", out.Body.String(), err)
	}
	item := <-items
	if item.Sender != "service:ops-runner" || item.RequestedBy != item.Sender || !turn.IsServiceInbox(item) {
		t.Fatalf("service attribution lost: %v", item)
	}
	if item.Kind != pb.InboxKind_INBOX_KIND_FYI || item.TaskClaims.GetUserId() != "bot:worker" || item.TaskClaims.GetScope() != "" || len(item.TaskClaims.GetRoles()) != 0 {
		t.Fatalf("service inherited user authority: %v", item)
	}
	owner := serviceRequest(srv.Handler(), "POST", "/v1/bots/worker/inbox", mintJWTWith(t, "alice@idp", nil), `{"kind":"fyi","body":"Owner note","sender":"service:ops-runner"}`)
	if owner.Code != http.StatusCreated {
		t.Fatalf("owner post: %d %s", owner.Code, owner.Body.String())
	}
	if item := <-items; item.Sender != "operator" || item.RequestedBy != "user:alice" {
		t.Fatalf("owner post changed: %v", item)
	}
}

func TestServiceTokenOnlyReachesInboxPost(t *testing.T) {
	t.Parallel()
	srv, items := serviceTestServer(t)
	paths := []string{"/ws", "/v1/ws", "/not-a-route", "/v1/bots/other/inbox", "/v1/bots/worker/inbox/", "/v1/bots/worker/../worker/inbox", "/v1/bots/%77orker/inbox"}
	paths = append(paths, muxPathLiterals(t)...)
	for path := range restRouteAuthTable() {
		paths = append(paths, path)
	}
	for _, path := range paths {
		for _, method := range []string{"GET", "POST", "PATCH", "DELETE", "OPTIONS", "HEAD", "PUT"} {
			t.Run(method+path, func(t *testing.T) {
				out := serviceRequest(srv.Handler(), method, path, serviceTestToken, `{"kind":"fyi","body":"hello"}`)
				if out.Code != http.StatusForbidden {
					t.Fatalf("%d %s", out.Code, out.Body.String())
				}
			})
		}
	}
	for _, method := range []string{"GET", "PUT", "PATCH", "DELETE", "OPTIONS", "HEAD", "CONNECT", "TRACE"} {
		out := serviceRequest(srv.Handler(), method, "/v1/bots/worker/inbox", serviceTestToken, `{"kind":"fyi","body":"hello"}`)
		if out.Code != http.StatusForbidden {
			t.Fatalf("inbox method %s: %d", method, out.Code)
		}
	}
	for _, kind := range []string{"", "question", "result", "answer", "unknown", "FYI"} {
		out := serviceRequest(srv.Handler(), "POST", "/v1/bots/worker/inbox", serviceTestToken, `{"kind":"`+kind+`","body":"hello"}`)
		if out.Code != http.StatusForbidden {
			t.Fatalf("kind %q: %d", kind, out.Code)
		}
	}
	req := httptest.NewRequest("POST", "/v1/bots/worker/inbox", strings.NewReader(`{"kind":"fyi","body":"hello"}`))
	req.Header.Set("Authorization", "Bearer "+serviceTestToken)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	out := httptest.NewRecorder()
	srv.Handler().ServeHTTP(out, req)
	if out.Code != http.StatusForbidden || len(items) != 0 {
		t.Fatal("service reached another operation")
	}
}

func TestServiceCredentialCannotAuthenticateAsUser(t *testing.T) {
	t.Parallel()
	srv, _ := serviceTestServer(t)
	for _, optional := range []bool{true, false} {
		srv.cfg.RequireAuth = !optional
		if optional {
			srv.cfg.JWTValidator = nil
		}
		req := httptest.NewRequest("GET", "/v1/session", nil)
		req.Header.Set("Authorization", "Bearer "+serviceTestToken)
		if _, err := srv.authenticate(req, false); err == nil {
			t.Fatal("service accepted as a user")
		}
		if err := srv.logins.put(&loginSession{ID: "cookie", UserID: "alice", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
		req.AddCookie(&http.Cookie{Name: LoginCookieName, Value: "cookie"})
		if _, err := srv.authenticateRequest(req); err == nil {
			t.Fatal("cookie promoted the service")
		}
		if out := serviceRequest(srv.Handler(), "GET", "/", serviceTestToken, ""); out.Code != http.StatusForbidden {
			t.Fatal("optional authentication admitted service to console")
		}
	}
	srv.cfg.JWTValidator = webAuthValidator(t)
	req := httptest.NewRequest("GET", "/v1/session", nil)
	req.Header.Set("Authorization", "Bearer "+mintJWTWith(t, "service:ops-runner", nil))
	if _, err := srv.authenticateRequest(req); err == nil {
		t.Fatal("user JWT claimed the service namespace")
	}
}

func TestServiceRateLimitAndReload(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv, items := serviceTestServer(t)
		post := func(token string) *httptest.ResponseRecorder {
			return serviceRequest(srv.Handler(), "POST", "/v1/bots/worker/inbox", token, `{"kind":"fyi","body":"hello"}`)
		}
		for range servicePostLimit {
			if out := post(serviceTestToken); out.Code != http.StatusCreated {
				t.Fatalf("post: %d", out.Code)
			}
			<-items
		}
		srv.ReloadServices([]config.GatewayService{serviceTestConfig()})
		out := post(serviceTestToken)
		seconds, err := strconv.Atoi(out.Header().Get("Retry-After"))
		if out.Code != http.StatusTooManyRequests || err != nil || seconds <= 0 {
			t.Fatalf("limit: %d %s", out.Code, out.Header())
		}
		const otherToken = "independent-service-token-long-enough"
		other := serviceTestConfig()
		other.Config.Name = "ci"
		other.TokenHash = sha256.Sum256([]byte(otherToken))
		srv.ReloadServices([]config.GatewayService{serviceTestConfig(), other})
		if out := post(otherToken); out.Code != http.StatusCreated {
			t.Fatalf("another service shared the exhausted window: %d", out.Code)
		}
		<-items
		time.Sleep(servicePostWindow)
		if out := post(serviceTestToken); out.Code != http.StatusCreated {
			t.Fatalf("window did not reset: %d", out.Code)
		}
		<-items
		replacement := serviceTestConfig()
		replacement.TokenHash = sha256.Sum256([]byte("replacement-service-token-long-enough"))
		srv.ReloadServices([]config.GatewayService{replacement})
		if out := post(serviceTestToken); out.Code != http.StatusForbidden {
			t.Fatal("rotated token survived")
		}
		if out := post("replacement-service-token-long-enough"); out.Code != http.StatusCreated {
			t.Fatal("new token rejected")
		}
		<-items
		srv.ReloadServices(nil)
		if out := post("replacement-service-token-long-enough"); out.Code != http.StatusForbidden {
			t.Fatal("removed service survived")
		}
		if len(items) != 0 {
			t.Fatal("refused posts entered inbox")
		}
	})
}

type pausedServiceBody struct {
	io.Reader
	entered, resume chan struct{}
	once            sync.Once
}

func (b *pausedServiceBody) Read(p []byte) (int, error) {
	b.once.Do(func() { close(b.entered); <-b.resume })
	return b.Reader.Read(p)
}

func TestServiceReloadRevokesInFlightAuthentication(t *testing.T) {
	t.Parallel()
	srv, items := serviceTestServer(t)
	body := &pausedServiceBody{Reader: strings.NewReader(`{"kind":"fyi","body":"hello"}`), entered: make(chan struct{}), resume: make(chan struct{})}
	request := httptest.NewRequest("POST", "/v1/bots/worker/inbox", body)
	request.Header.Set("Authorization", "Bearer "+serviceTestToken)
	response := httptest.NewRecorder()
	var workers sync.WaitGroup
	workers.Go(func() { srv.Handler().ServeHTTP(response, request) })
	<-body.entered
	srv.ReloadServices(nil)
	close(body.resume)
	workers.Wait()
	if response.Code != http.StatusForbidden || len(items) != 0 {
		t.Fatal("cached authentication survived reload")
	}
}

func TestServiceBodyLimitsAndAudit(t *testing.T) {
	t.Parallel()
	srv, items := serviceTestServer(t)
	var logs bytes.Buffer
	srv.log = slog.New(slog.NewJSONHandler(&logs, nil))
	for _, tc := range []struct {
		name, body string
		status     int
	}{
		{name: "accepted", body: `{"kind":"fyi","body":"hello"}`, status: 201},
		{name: "kind refused", body: `{"kind":"question","body":"hello"}`, status: 403},
		{name: "missing body", body: `{"kind":"fyi"}`, status: 400},
		{name: "large body", body: `{"kind":"fyi","body":"` + strings.Repeat("x", memory.MaxInboxBody+1) + `"}`, status: 400},
		{name: "large request", body: strings.Repeat(" ", int(consoleBodyLimit)) + `{}`, status: 413},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := serviceRequest(srv.Handler(), "POST", "/v1/bots/worker/inbox", serviceTestToken, tc.body)
			if out.Code != tc.status {
				t.Fatalf("status %d: %s", out.Code, out.Body.String())
			}
		})
	}
	if len(items) != 1 {
		t.Fatal("invalid post entered inbox")
	}
	for _, field := range []string{`"service":"ops-runner"`, `"bot":"worker"`, `"kind":"fyi"`, `"reason":"accepted"`, `"reason":"kind_forbidden"`} {
		if !strings.Contains(logs.String(), field) {
			t.Fatalf("audit missing %s: %s", field, &logs)
		}
	}
	if strings.Contains(logs.String(), serviceTestToken) {
		t.Fatal("audit leaked token")
	}
}

func TestServiceTokenComparisonUsesAllDigests(t *testing.T) {
	t.Parallel()
	srv, _ := serviceTestServer(t)
	services := []config.GatewayService{serviceTestConfig(), {Config: config.GatewayServiceConfig{Name: "ci"}, TokenHash: sha256.Sum256([]byte("other-token-long-enough-for-a-service"))}}
	srv.ReloadServices(services)
	for _, token := range []string{serviceTestToken, "other-token-long-enough-for-a-service", "unknown", "", strings.Repeat("x", 4096)} {
		got := srv.serviceForToken(token)
		want := slices.Contains([]string{serviceTestToken, "other-token-long-enough-for-a-service"}, token)
		if (got != nil) != want {
			t.Fatal("unexpected token match")
		}
	}
	file, err := parser.ParseFile(token.NewFileSet(), "rest_services.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	checked := false
	for _, declaration := range file.Decls {
		fn, ok := declaration.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "serviceForToken" {
			continue
		}
		for _, statement := range fn.Body.List {
			if _, ok := statement.(*ast.RangeStmt); ok {
				break
			}
			ast.Inspect(statement, func(node ast.Node) bool {
				if _, ok := node.(*ast.ReturnStmt); ok {
					t.Error("unknown tokens can bypass the digest comparison path")
				}
				return true
			})
		}
		ast.Inspect(fn.Body, func(node ast.Node) bool {
			loop, ok := node.(*ast.RangeStmt)
			if !ok {
				return true
			}
			ast.Inspect(loop.Body, func(node ast.Node) bool {
				switch node := node.(type) {
				case *ast.ReturnStmt, *ast.BranchStmt:
					t.Error("token comparison exits before visiting every digest")
				case *ast.CallExpr:
					if selector, ok := node.Fun.(*ast.SelectorExpr); ok && selector.Sel.Name == "ConstantTimeCompare" {
						checked = true
					}
				}
				return true
			})
			return false
		})
	}
	if !checked {
		t.Fatal("token path does not compare all candidates in constant time")
	}
}

func TestServiceReloadConcurrentPosts(t *testing.T) {
	t.Parallel()
	srv, items := serviceTestServer(t)
	handler := srv.Handler()
	var workers sync.WaitGroup
	workers.Go(func() {
		for range 20 {
			srv.ReloadServices(nil)
			srv.ReloadServices([]config.GatewayService{serviceTestConfig()})
		}
	})
	for range 2 {
		workers.Go(func() {
			for range 20 {
				out := serviceRequest(handler, "POST", "/v1/bots/worker/inbox", serviceTestToken, `{"kind":"fyi","body":"hello"}`)
				if out.Code != 201 && out.Code != 403 {
					t.Errorf("concurrent status: %d", out.Code)
				}
			}
		})
	}
	workers.Wait()
	for len(items) > 0 {
		item := <-items
		if !turn.IsServiceInbox(proto.Clone(item).(*pb.BotInboxItem)) {
			t.Fatal("post lost service identity")
		}
	}
}
