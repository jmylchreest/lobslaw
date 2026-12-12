package node

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/hearth"
	"github.com/jmylchreest/lobslaw/internal/memory/memorytest"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
)

func TestHearthStoreReservesCompletionSpace(t *testing.T) {
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	store := hearthStore{key: key}
	for _, r := range []hearth.WorkspaceRecord{
		{Data: make([]byte, hearthJSONLimit-1), ReserveBytes: 512},
		{Data: []byte("{}"), ReserveBytes: hearthCompressedLimit},
	} {
		if err := store.Save(t.Context(), "user:alice", r); !errors.Is(err, hearth.ErrWorkspaceFull) {
			t.Fatalf("quota error: %v", err)
		}
	}
}

// Observe the actual quota decisions without changing what the store accepts.
type observedHearthStore struct {
	hearthStore
	reserved int
	rejected int
}

func (s *observedHearthStore) Save(ctx context.Context, owner string, r hearth.WorkspaceRecord) error {
	err := s.hearthStore.Save(ctx, owner, r)
	if errors.Is(err, hearth.ErrWorkspaceFull) {
		s.rejected++
	}
	if err == nil {
		s.reserved = r.ReserveBytes
	}
	return err
}

// Use the real workspace encoding. Repetition reaches the JSON limit first,
// whereas deterministic high-entropy text reaches the gzip limit first.
func fillHearthQuota(t *testing.T, data []byte, reserve int, compressed bool) []byte {
	t.Helper()
	before, after, ok := bytes.Cut(data, []byte(`"notes":{}`))
	if !ok {
		t.Fatal("expected empty notes")
	}
	before = append(bytes.Clone(before), `"notes":{"padding":"`...)
	after = append([]byte(`"}`), after...)
	if !compressed {
		return append(append(before, bytes.Repeat([]byte("x"), hearthJSONLimit-reserve-len(before)-len(after))...), after...)
	}
	raw := make([]byte, 2*hearthCompressedLimit)
	if _, err := rand.NewChaCha8([32]byte{}).Read(raw); err != nil {
		t.Fatal(err)
	}
	padding := base64.RawStdEncoding.EncodeToString(raw)
	// Allow a few bytes of variation in gzip headers and block boundaries.
	lo, hi := 0, len(padding)
	for lo <= hi {
		mid := (lo + hi) / 2
		candidate := append(append(before, padding[:mid]...), after...)
		var packed bytes.Buffer
		w := gzip.NewWriter(&packed)
		if _, err := w.Write(candidate); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		spare := hearthCompressedLimit - reserve - packed.Len()
		switch {
		case spare < 0:
			hi = mid - 1
		case spare > 32:
			lo = mid + 1
		default:
			return candidate
		}
	}
	t.Fatal("could not reach gzip boundary")
	return nil
}

func TestHearthCompletionAtStorageLimits(t *testing.T) {
	for _, limit := range []string{"json", "gzip"} {
		t.Run(limit, func(t *testing.T) {
			ctx := t.Context()
			const owner = "user:alice"
			n := scheduledContextNode(t, compute.NewMockProvider())
			memorytest.ActivateContracts(t, n.raft, 8)
			key, err := crypto.GenerateKey()
			if err != nil {
				t.Fatal(err)
			}
			base := hearthStore{store: n.store, raft: n.raft, key: key}
			store := &observedHearthStore{hearthStore: base}
			open := func(opts hearth.Options) *hearth.Service {
				t.Helper()
				s, err := hearth.OpenReplicated(t.TempDir(), opts, store)
				if err != nil {
					t.Fatal(err)
				}
				return s
			}
			s := open(hearth.Options{Submit: func(context.Context, string, hearth.Job) error { return nil }})
			for _, name := range []string{"first", "second"} {
				res := httptest.NewRecorder()
				body := fmt.Sprintf(`{"request":%q,"title":%q,"outcome":"Check","bot":"worker"}`, name, name)
				s.Serve(res, httptest.NewRequestWithContext(ctx, "POST", "/v1/hearth/jobs", strings.NewReader(body)), owner)
				if res.Code != 200 {
					t.Fatalf("create: %d %s", res.Code, res.Body)
				}
			}
			s.Tick(ctx)
			records, err := store.Load(ctx)
			if err != nil {
				t.Fatal(err)
			}
			active := records[owner]
			active.ReserveBytes = store.reserved
			if active.ReserveBytes <= 0 {
				t.Fatal("missing active reservations")
			}
			active.Data = fillHearthQuota(t, active.Data, active.ReserveBytes, limit == "gzip")
			if err := store.Save(ctx, owner, active); err != nil {
				t.Fatal(err)
			}

			// A large but valid report exceeds the remaining space in either format.
			raw := make([]byte, 16<<10)
			if _, err := rand.NewChaCha8([32]byte{1}).Read(raw); err != nil {
				t.Fatal(err)
			}
			report := base64.StdEncoding.EncodeToString(raw)
			s = open(hearth.Options{Read: func(_ context.Context, _ string, j hearth.Job) (hearth.Outcome, error) {
				if j.Title == "second" {
					return hearth.Outcome{State: "working"}, nil
				}
				return hearth.Outcome{State: "done", Task: "worker-task", Text: report}, nil
			}})
			s.Tick(ctx)
			if store.rejected != 1 || store.reserved*2 != active.ReserveBytes {
				t.Fatalf("expected one rejected report and one remaining reservation, got %d and %d bytes", store.rejected, store.reserved)
			}
			reopened := open(hearth.Options{})
			res := httptest.NewRecorder()
			reopened.Serve(res, httptest.NewRequestWithContext(ctx, "GET", "/v1/hearth", nil), owner)
			var snap hearth.Snapshot
			if err := json.Unmarshal(res.Body.Bytes(), &snap); err != nil || res.Code != 200 {
				t.Fatalf("reopen: %d %v", res.Code, err)
			}
			if len(snap.Jobs) != 2 || len(snap.Artifacts) != 0 || len(snap.Deliveries) != 0 {
				t.Fatal("missing jobs or partially saved report")
			}
			jobs := map[string]hearth.Job{}
			for _, j := range snap.Jobs {
				jobs[j.Title] = j
			}
			if first := jobs["first"]; first.State != "failed" || first.Task != "worker-task" || !strings.Contains(first.Error, "full") || first.Ended.IsZero() {
				t.Fatalf("compact completion: %+v", first)
			}
			if second := jobs["second"]; second.State != "working" || !second.Ended.IsZero() {
				t.Fatalf("other job: %+v", second)
			}
		})
	}
}
