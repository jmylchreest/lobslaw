package node

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	jwtlib "github.com/golang-jwt/jwt/v5"
	"google.golang.org/grpc"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/console"
	"github.com/jmylchreest/lobslaw/internal/gateway"
	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/pkg/auth"
	"github.com/jmylchreest/lobslaw/pkg/config"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// memoryOwnerFixture wires console.Service to a bot with one long-term fact
// for alice, one foreign fact for bob, and an episodic transcript row that
// must never surface in the memory list.
func memoryOwnerFixture(t *testing.T) (*console.Service, *memory.Store, *types.Claims, string, string) {
	t.Helper()
	n, _ := routineRaftNode(t, "memory-owner", true)
	if err := n.raft.WaitForLeader(t.Context(), 5*time.Second); err != nil {
		t.Fatal(err)
	}
	activateTeamFixture(t, n.store)
	n.botSvc = memory.NewBotService(n.raft, n.store)
	for _, bot := range []*pb.BotRecord{{Id: "fern", Owner: "user:alice", Enabled: true}, {Id: "other", Owner: "user:bob", Enabled: true}} {
		if _, err := n.botSvc.Put(t.Context(), bot, 0); err != nil {
			t.Fatal(err)
		}
	}
	ingester, err := memory.NewEpisodicIngester(n.raft, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := ingester.IngestTurn(t.Context(), memory.EpisodicTurn{Owner: "bot:fern", Channel: "bot", ChatID: "fern", UserID: "alice", UserMessage: "My favourite biscuit is custard cream", AssistReply: "I will remember.", CompletedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	fact := &pb.EpisodicRecord{Event: "My favourite biscuit is custard cream", Context: "The old detail", Owner: "bot:fern", Visibility: pb.Visibility_VISIBILITY_PRIVATE, Retention: pb.Retention_RETENTION_LONG_TERM}
	id, err := memory.Remember(t.Context(), n.raft, nil, 0, fact)
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := memory.Remember(t.Context(), n.raft, nil, 0, &pb.EpisodicRecord{Event: "Bob's private fact", Owner: "bot:other", Visibility: pb.Visibility_VISIBILITY_PRIVATE, Retention: pb.Retention_RETENTION_LONG_TERM})
	if err != nil {
		t.Fatal(err)
	}
	// A derived vector copy of the fact must be removable, not left to keep
	// recalling the old text.
	raw, err := proto.Marshal(&pb.VectorRecord{Id: "old-vector", Text: fact.Event, SourceIds: []string{id}, Embedding: []float32{1, 0}, Owner: "bot:fern", Visibility: pb.Visibility_VISIBILITY_PRIVATE})
	if err != nil {
		t.Fatal(err)
	}
	if err := n.store.Put(memory.BucketVectorRecords, "old-vector", raw); err != nil {
		t.Fatal(err)
	}
	return console.New(console.Config{Bots: n.botSvc, Memory: n.newMemoryLister()}), n.store, &types.Claims{UserID: "alice"}, id, foreign
}

func TestConsoleMemoryFactsAndOwnerChanges(t *testing.T) {
	t.Parallel()
	svc, store, alice, id, foreign := memoryOwnerFixture(t)
	rows, total, err := svc.Memory(t.Context(), alice, "fern")
	if err != nil || total != 1 || len(rows) != 1 || rows[0].ID != id {
		t.Fatalf("facts only: %+v total=%d err=%v", rows, total, err)
	}
	for _, replacement := range []*string{nil, new("changed by someone else")} {
		if err := svc.ChangeMemory(t.Context(), &types.Claims{UserID: "bob", Roles: []string{"operator"}}, "fern", id, replacement); !errors.Is(err, console.ErrForbidden) {
			t.Fatalf("non-owner: %v", err)
		}
		// Another owner's record answers as missing, so its ID's existence is not disclosed.
		if err := svc.ChangeMemory(t.Context(), alice, "fern", foreign, replacement); !errors.Is(err, types.ErrNotFound) {
			t.Fatalf("foreign memory: %v", err)
		}
	}
	if err := svc.ChangeMemory(t.Context(), nil, "fern", id, nil); !errors.Is(err, console.ErrUnauthenticated) {
		t.Fatalf("anonymous: %v", err)
	}
	if err := svc.ChangeMemory(t.Context(), alice, "fern", id, new("  ")); !errors.Is(err, console.ErrInvalid) {
		t.Fatalf("empty fact: %v", err)
	}
	if err := svc.ChangeMemory(t.Context(), alice, "fern", "missing", nil); !errors.Is(err, types.ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
	if err := svc.ChangeMemory(t.Context(), alice, "fern", id, new("My favourite biscuit is ginger nut")); err != nil {
		t.Fatal(err)
	}
	for _, target := range []struct{ bucket, id string }{{memory.BucketEpisodicRecords, id}, {memory.BucketVectorRecords, "old-vector"}} {
		if _, err := store.Get(target.bucket, target.id); !errors.Is(err, types.ErrNotFound) {
			t.Fatalf("old recall copy %s remains: %v", target.id, err)
		}
	}
	rows, total, err = svc.Memory(t.Context(), alice, "fern")
	if err != nil || total != 1 || rows[0].Text != "My favourite biscuit is ginger nut" {
		t.Fatalf("edited facts: %+v %d %v", rows, total, err)
	}
	search := func(query string) compute.MemorySearch {
		t.Helper()
		result, err := compute.SearchMemories(t.Context(), store, nil, memory.For(identity.Bot("fern")), query, "", 10)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	if got := search("custard cream"); len(got.Hits) != 0 {
		t.Fatalf("old fact recalled from transcript: %+v", got)
	}
	if got := search("ginger nut"); len(got.Hits) != 1 || strings.Contains(got.Hits[0].Record.Context, "old detail") {
		t.Fatalf("new fact not recalled cleanly: %+v", got)
	}
	if err := svc.ChangeMemory(t.Context(), alice, "fern", rows[0].ID, nil); err != nil {
		t.Fatal(err)
	}
	if got := search("ginger nut"); len(got.Hits) != 0 {
		t.Fatalf("deleted fact recalled: %+v", got)
	}
	rows, total, err = svc.Memory(t.Context(), alice, "fern")
	if err != nil || total != 0 || len(rows) != 0 {
		t.Fatalf("deleted list: %+v %d %v", rows, total, err)
	}
	if _, err := store.Get(memory.BucketEpisodicRecords, foreign); err != nil {
		t.Fatalf("foreign fact changed: %v", err)
	}
}

func TestConsoleMemoryHTTP(t *testing.T) {
	t.Parallel()
	for _, remote := range []bool{false, true} {
		t.Run(map[bool]string{false: "local", true: "remote"}[remote], func(t *testing.T) {
			n, _ := routineRaftNode(t, "memory-http", true)
			if err := n.raft.WaitForLeader(t.Context(), 5*time.Second); err != nil {
				t.Fatal(err)
			}
			activateTeamFixture(t, n.store)
			n.botSvc = memory.NewBotService(n.raft, n.store)
			if _, err := n.botSvc.Put(t.Context(), &pb.BotRecord{Id: "fern", Owner: "user:alice", Enabled: true}, 0); err != nil {
				t.Fatal(err)
			}
			id, err := memory.Remember(t.Context(), n.raft, nil, 0, &pb.EpisodicRecord{Owner: "bot:fern", Visibility: pb.Visibility_VISIBILITY_PRIVATE, Retention: pb.Retention_RETENTION_LONG_TERM, Event: "I prefer tea"})
			if err != nil {
				t.Fatal(err)
			}
			const secret = "memory-test-secret-at-least-32-bytes"
			validator, err := auth.NewValidator(auth.Config{AllowHS256: true, HS256Secret: secret})
			if err != nil {
				t.Fatal(err)
			}
			cfg := gateway.RESTConfig{RequireAuth: true, JWTValidator: validator, Identity: identity.NewResolver(nil), Bots: n.botSvc, Memory: n.newMemoryLister(), Users: []config.UserConfig{{ID: "alice", Channels: []config.UserChannelAddrConfig{{Type: gateway.ChannelREST, Address: "alice@idp"}}}, {ID: "bob", Channels: []config.UserChannelAddrConfig{{Type: gateway.ChannelREST, Address: "bob@idp"}}}}}
			backend := gateway.NewServer(cfg, nil)
			server := backend
			if remote {
				listener := bufconn.Listen(1 << 20)
				dir := t.TempDir()
				backendCreds := soulTestCreds(t, dir, "memory-backend")
				webCreds := soulTestCreds(t, dir, "memory-web")
				peer := grpc.NewServer(grpc.Creds(backendCreds.ServerCreds()))
				pb.RegisterConsoleServiceServer(peer, backend)
				go func() { _ = peer.Serve(listener) }()
				t.Cleanup(peer.Stop)
				conn, err := grpc.NewClient("passthrough:///127.0.0.1", grpc.WithTransportCredentials(webCreds.ClientCreds()), grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }))
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = conn.Close() })
				cfg.RemoteConsole = pb.NewConsoleServiceClient(conn)
				server = gateway.NewServer(cfg, nil)
			}
			request := func(user, method, path, body string, want int) string {
				t.Helper()
				token, err := jwtlib.NewWithClaims(jwtlib.SigningMethodHS256, jwtlib.MapClaims{"sub": user + "@idp", "exp": time.Now().Add(time.Hour).Unix()}).SignedString([]byte(secret))
				if err != nil {
					t.Fatal(err)
				}
				req := httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(t.Context())
				req.Header.Set("Authorization", "Bearer "+token)
				req.Header.Set("Content-Type", "application/json")
				response := httptest.NewRecorder()
				server.Handler().ServeHTTP(response, req)
				if response.Code != want {
					t.Fatalf("%s %s: %d %s; want %d", method, path, response.Code, response.Body.String(), want)
				}
				return response.Body.String()
			}
			request("bob", http.MethodPatch, "/v1/bots/fern/memory", `{"id":"`+id+`","text":"stolen"}`, http.StatusForbidden)
			request("alice", http.MethodPatch, "/v1/bots/fern/memory", `{"id":"`+id+`"}`, http.StatusBadRequest)
			request("alice", http.MethodDelete, "/v1/bots/fern/memory?id=missing", "", http.StatusNotFound)
			request("alice", http.MethodPatch, "/v1/bots/fern/memory", `{"id":"`+id+`","text":"I prefer coffee"}`, http.StatusNoContent)
			body := request("alice", http.MethodGet, "/v1/bots/fern/memory", "", http.StatusOK)
			var list struct{ Records []console.MemoryRecordView }
			if err := json.Unmarshal([]byte(body), &list); err != nil {
				t.Fatal(err)
			}
			if len(list.Records) != 1 || list.Records[0].Text != "I prefer coffee" {
				t.Fatalf("edited list: %s", body)
			}
			request("alice", http.MethodDelete, "/v1/bots/fern/memory?id="+list.Records[0].ID, "", http.StatusNoContent)
			body = request("alice", http.MethodGet, "/v1/bots/fern/memory", "", http.StatusOK)
			if !strings.Contains(body, `"records":[]`) {
				t.Fatalf("deleted list: %s", body)
			}
		})
	}
}

func TestConsoleMemoryUnavailableFailsClosed(t *testing.T) {
	t.Parallel()
	n := reviewNode(t)
	activateTeamFixture(t, n.store)
	n.botSvc = memory.NewBotService(nil, n.store)
	raw, err := proto.Marshal(&pb.BotRecord{Id: "fern", Owner: "user:alice", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := n.store.Put(memory.BucketBots, "fern", raw); err != nil {
		t.Fatal(err)
	}
	raw, err = proto.Marshal(&pb.EpisodicRecord{Id: "fact", Owner: "bot:fern", Event: "I prefer tea", Retention: pb.Retention_RETENTION_LONG_TERM})
	if err != nil {
		t.Fatal(err)
	}
	if err := n.store.Put(memory.BucketEpisodicRecords, "fact", raw); err != nil {
		t.Fatal(err)
	}
	svc := console.New(console.Config{Bots: n.botSvc, Memory: n.newMemoryLister()})
	for _, text := range []*string{nil, new("I prefer coffee")} {
		if err := svc.ChangeMemory(t.Context(), &types.Claims{UserID: "alice"}, "fern", "fact", text); !errors.Is(err, console.ErrUnavailable) {
			t.Fatalf("no raft: %v", err)
		}
	}
	if err := n.store.Put(memory.BucketEpisodicRecords, "broken", []byte("invalid protobuf /private/path")); err != nil {
		t.Fatal(err)
	}
	if err := svc.ChangeMemory(t.Context(), &types.Claims{UserID: "alice"}, "fern", "broken", nil); err != console.ErrUnavailable {
		t.Fatalf("corrupt record leaked error: %v", err)
	}
	got, err := n.store.Get(memory.BucketEpisodicRecords, "fact")
	if err != nil || string(got) != string(raw) {
		t.Fatalf("unavailable write changed fact: %v", err)
	}
}

func TestMemoryReplacementIDIsStableForARetriedEdit(t *testing.T) {
	t.Parallel()
	when := timestamppb.New(time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC))
	first, again := memoryReplacementID(when, "01JORIGINAL", "I prefer coffee"), memoryReplacementID(when, "01JORIGINAL", "I prefer coffee")
	if first != again || first == memoryReplacementID(when, "01JORIGINAL", "I prefer tea") {
		t.Fatalf("replacement IDs: %s %s", first, again)
	}
}
