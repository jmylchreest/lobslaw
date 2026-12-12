package hearth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

type completionStore struct {
	memWorkspaceStore
	reject   error
	reserved int
}

func (s *completionStore) Save(ctx context.Context, owner string, record WorkspaceRecord) error {
	s.reserved = record.ReserveBytes
	if bytes.Contains(record.Data, []byte(`"state":"delivered"`)) && s.reject != nil {
		return s.reject
	}
	return s.memWorkspaceStore.Save(ctx, owner, record)
}

func TestCompletionCapacity(t *testing.T) {
	for _, quota := range []bool{false, true} {
		t.Run(fmt.Sprintf("quota=%t", quota), func(t *testing.T) {
			store := &completionStore{memWorkspaceStore: memWorkspaceStore{records: map[string]WorkspaceRecord{}}, reject: errors.New("temporarily unavailable")}
			if quota {
				store.reject = ErrWorkspaceFull
			}
			reads := 0
			open := func() *Service {
				s, err := OpenReplicated(t.TempDir(), Options{Read: func(context.Context, string, Job) (Outcome, error) {
					reads++
					return Outcome{State: "done", Task: "task", Text: "report"}, nil
				}}, store)
				if err != nil {
					t.Fatal(err)
				}
				if err := s.ready(t.Context()); err != nil {
					t.Fatal(err)
				}
				return s
			}
			s := open()
			if err := s.edit(testOwner, func(w *workspace) error {
				w.Jobs["j"] = &Job{ID: "j", State: "working", Title: "Report", Formats: []string{"pdf"}}
				w.Schedules["daily"] = &Schedule{ID: "daily", Last: "j", Title: "Daily", Outcome: "Check", Bot: "pip", Next: time.Now().Add(time.Hour)}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if store.reserved == 0 {
				t.Fatal("no completion headroom")
			}
			s.Tick(t.Context())
			s = open()
			w := s.state[testOwner]
			j := w.Jobs["j"]
			if len(w.Artifacts)+len(w.Deliveries)+len(w.Blobs) != 0 {
				t.Fatal("partial result persisted")
			}
			if quota {
				if j.State != "failed" || !strings.Contains(j.Error, "full") || j.Task != "task" || j.Ended.IsZero() || store.reserved != 0 {
					t.Fatalf("completion: %+v", j)
				}
				s.Tick(t.Context())
				if reads != 1 {
					t.Fatal("kept polling finished work")
				}
				if err := s.runSchedule(t.Context(), testOwner, "daily", true); err != nil {
					t.Fatal(err)
				}
			} else {
				if j.State != "working" {
					t.Fatal("transient failure became terminal")
				}
				store.reject = nil
				s.Tick(t.Context())
				if s.state[testOwner].Jobs["j"].State != "delivered" {
					t.Fatal("delivery did not recover")
				}
			}
		})
	}
}

func TestFullInboxKeepsCompletedArtifact(t *testing.T) {
	s, err := Open(t.TempDir(), Options{Read: func(context.Context, string, Job) (Outcome, error) {
		return Outcome{State: "done", Text: "report"}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	w := newWorkspace()
	s.state[testOwner] = w
	w.Jobs["j"] = &Job{ID: "j", State: "working"}
	for i := range maxDeliveries {
		id := fmt.Sprint(i)
		w.Deliveries[id] = &Delivery{ID: id}
	}
	s.Tick(t.Context())
	w = s.state[testOwner]
	j := w.Jobs["j"]
	if j.State != "delivered" || j.Error == "" || j.Delivery != "" || w.Artifacts[j.Artifact] == nil || len(w.Deliveries) != maxDeliveries {
		t.Fatalf("completion: %+v", j)
	}
}
