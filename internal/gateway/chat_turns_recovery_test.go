package gateway

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
)

func TestGatewayStartsWithUnreadableChatJournalRecords(t *testing.T) {
	for _, damage := range []string{"ciphertext", "json", "missing-key", "replaced-key"} {
		t.Run(damage, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "auth", "browser-sessions.json")
			journal := newChatTurns()
			if err := journal.open(t.Context(), path); err != nil {
				t.Fatal(err)
			}
			for _, id := range []string{"good", "bad"} {
				_, created, err := journal.create("alice", chatTurnRequest{ID: id, Bot: id, Message: "journal-private-message"}, func() {})
				if err != nil || !created {
					t.Fatalf("create %s: %v", id, err)
				}
				journal.wg.Done()
				if err := journal.event("alice", id, "reply", json.RawMessage(`{"text":"journal-private-result"}`)); err != nil {
					t.Fatal(err)
				}
			}
			badPath := filepath.Join(journal.dir, chatTurnKey("alice", "bad")+".turn")
			keyPath := filepath.Join(journal.dir, "journal.key")
			keyChanged := damage == "missing-key" || damage == "replaced-key"
			switch damage {
			case "ciphertext":
				if err := os.WriteFile(badPath, []byte("corrupted ciphertext"), 0o600); err != nil {
					t.Fatal(err)
				}
			case "json":
				sealed, err := journal.cipher.Seal([]byte("journal-private-invalid-json"))
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(badPath, sealed, 0o600); err != nil {
					t.Fatal(err)
				}
			case "missing-key":
				if err := os.Remove(keyPath); err != nil {
					t.Fatal(err)
				}
			case "replaced-key":
				key, err := crypto.GenerateKey()
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(keyPath, key[:], 0o600); err != nil {
					t.Fatal(err)
				}
			}
			badBytes, err := os.ReadFile(badPath)
			if err != nil {
				t.Fatal(err)
			}
			var logs bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn}))
			server := startWebREST(t, &captureRunner{}, func(c *RESTConfig) { c.LoginSessionFile, c.Logger = path, logger })
			response := doJSON(t, http.MethodGet, webBaseURL(server)+"/healthz", "", nil)
			_ = response.Body.Close()
			if response.StatusCode != http.StatusOK {
				t.Fatalf("gateway health: %d", response.StatusCode)
			}
			if server.chatTurns.get("alice", "bad") != nil {
				t.Fatal("unreadable record was admitted")
			}
			assertHealthyJournalRecord(t, server.chatTurns, keyChanged)
			quarantines, err := filepath.Glob(badPath + ".unreadable-*")
			if err != nil || len(quarantines) != 1 {
				t.Fatalf("bad record not quarantined: %v %v", quarantines, err)
			}
			preserved, err := os.ReadFile(quarantines[0])
			if err != nil || !bytes.Equal(preserved, badBytes) {
				t.Fatal("quarantine lost the original bytes", err)
			}
			if !strings.Contains(logs.String(), "record unreadable") || strings.Contains(logs.String(), "journal-private") {
				t.Fatalf("quarantine logging missing or exposed content: %s", logs.String())
			}
			reopened := newChatTurns()
			if err := reopened.open(t.Context(), path); err != nil {
				t.Fatal("quarantined records prevented another restart", err)
			}
			assertHealthyJournalRecord(t, reopened, keyChanged)
		})
	}
}

func assertHealthyJournalRecord(t *testing.T, journal *chatTurns, keyChanged bool) {
	t.Helper()
	good := journal.get("alice", "good")
	if keyChanged {
		if good != nil {
			t.Fatal("record sealed with the old key was admitted")
		}
		return
	}
	if good == nil || good.State != "completed" || !strings.Contains(string(good.Data), "journal-private-result") {
		t.Fatal("healthy cached reply was lost")
	}
	if journal.get("bob", "good") != nil {
		t.Fatal("cached reply leaked across owners")
	}
}

func TestChatJournalFailedEventReleasesConversationWithoutReplay(t *testing.T) {
	journal := newChatTurns()
	if err := journal.open(t.Context(), filepath.Join(t.TempDir(), "sessions.json")); err != nil {
		t.Fatal(err)
	}
	request := chatTurnRequest{ID: "first", Bot: "worker", Message: "work"}
	if _, created, err := journal.create("alice", request, func() {}); err != nil || !created {
		t.Fatal(err)
	}
	journal.wg.Done()
	// Make writes fail independently of the effective uid or directory modes.
	backup := journal.dir + ".saved"
	if err := os.Rename(journal.dir, backup); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(journal.dir, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := journal.event("alice", "first", "reply", json.RawMessage(`{"text":"done"}`)); err == nil {
		t.Fatal("expected persistence failure")
	}
	if got := journal.get("alice", "first"); got.State != "interrupted" || got.Event != "error" {
		t.Fatalf("failed write left conversation active: %+v", got)
	}
	if err := os.Remove(journal.dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(backup, journal.dir); err != nil {
		t.Fatal(err)
	}
	if _, created, err := journal.create("alice", request, func() {}); err != nil || created {
		t.Fatal("interrupted request was replayed", err)
	}
	request.ID = "next"
	if _, created, err := journal.create("alice", request, func() {}); err != nil || !created {
		t.Fatal("conversation was not released after failed save", err)
	}
	journal.wg.Done()
}

// A heartbeat updates the live turn but must not reseal and fsync its journal record.
func TestChatTurnHeartbeatDoesNotRewriteTheJournal(t *testing.T) {
	journal := newChatTurns()
	if err := journal.open(t.Context(), filepath.Join(t.TempDir(), "auth", "browser-sessions.json")); err != nil {
		t.Fatal(err)
	}
	if _, created, err := journal.create("alice", chatTurnRequest{ID: "live", Bot: "chief", Message: "hello"}, func() {}); err != nil || !created {
		t.Fatalf("create: %v", err)
	}
	defer journal.wg.Done()
	path := filepath.Join(journal.dir, chatTurnKey("alice", "live")+".turn")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, tick := range []string{"typing", "working", "typing"} {
		if err := journal.event("alice", "live", tick, json.RawMessage(`{}`)); err != nil {
			t.Fatal(err)
		}
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("a heartbeat rewrote the durable journal record")
	}
	if got := journal.get("alice", "live"); got.Event != "typing" || got.State != "running" {
		t.Fatalf("live turn = %s/%s, want running/typing", got.State, got.Event)
	}
	if err := journal.event("alice", "live", "reply", json.RawMessage(`{"text":"done"}`)); err != nil {
		t.Fatal(err)
	}
	if final, err := os.ReadFile(path); err != nil || bytes.Equal(final, before) {
		t.Fatalf("the completion was not made durable: %v", err)
	}
}

func TestRetainedChatQueuedSurvivesHeartbeats(t *testing.T) {
	journal := newChatTurns()
	if err := journal.open(t.Context(), filepath.Join(t.TempDir(), "auth", "browser-sessions.json")); err != nil {
		t.Fatal(err)
	}
	if _, created, err := journal.create("alice", chatTurnRequest{ID: "wait", Bot: "chief", Message: "hello"}, func() {}); err != nil || !created {
		t.Fatalf("create: %v", err)
	}
	defer journal.wg.Done()
	if err := journal.event("alice", "wait", "queued", json.RawMessage(`{"ahead":2}`)); err != nil {
		t.Fatal(err)
	}
	for _, tick := range []string{"typing", "working", "interim"} {
		if err := journal.event("alice", "wait", tick, json.RawMessage(`{}`)); err != nil {
			t.Fatal(err)
		}
		if got := journal.get("alice", "wait"); got.Event != "queued" || string(got.Data) != `{"ahead":2}` {
			t.Fatalf("%s replaced the queue position: %s %s", tick, got.Event, got.Data)
		}
	}
	if err := journal.event("alice", "wait", "started", json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	if got := journal.get("alice", "wait"); got.Event != "started" || got.State != "running" {
		t.Fatalf("after start = %s/%s, want running/started", got.State, got.Event)
	}
}

func TestQueueNoticesStopBeforeTheResponseEnds(t *testing.T) {
	var sent []int
	ctx, stop := queueNotices(t.Context(), func(ahead int) { sent = append(sent, ahead) })
	notice := turn.QueueNoticeFrom(ctx)
	notice(1)
	stop()
	notice(-1)
	if !slices.Equal(sent, []int{1}) {
		t.Fatalf("sent = %v, want [1]: nothing may reach a finished response", sent)
	}
}
