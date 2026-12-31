package hearth

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"
)

// asked keeps what the owner filled in, so a retry can be told from other settings.
func (a Schedule) asked() (string, any) {
	a.ID, a.Paused, a.Next, a.Last, a.Status, a.Completed, a.History = "", false, time.Time{}, "", "", time.Time{}, nil
	a.Days = slices.Sorted(slices.Values(a.Days))
	return a.Request, a
}

func (m monitorRecord) asked() (string, any) {
	m.ID, m.Paused, m.Next, m.Last, m.Status, m.History, m.Seen, m.Attempt = "", false, time.Time{}, time.Time{}, "", nil, "", ""
	return m.Request, m
}

// savedAs is the record a request already made, or a conflict when the request is reused for other settings.
func savedAs[T interface{ asked() (string, any) }](records map[string]*T, in T) (*T, error) {
	request, want := in.asked()
	if request == "" {
		return nil, nil
	}
	if len(request) > 96 {
		return nil, errors.New("request ID is too long")
	}
	for _, record := range records {
		saved, held := (*record).asked()
		if saved != request {
			continue
		}
		a, err := json.Marshal(held)
		if err != nil {
			return nil, err
		}
		b, err := json.Marshal(want)
		if err != nil {
			return nil, err
		}
		if !bytes.Equal(a, b) {
			return nil, fmt.Errorf("%w: this request was already saved with other settings", errConflict)
		}
		return record, nil
	}
	return nil, nil
}

func (s *Service) savedSchedule(owner string, in Schedule) (*Schedule, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if w := s.state[owner]; w != nil {
		return savedAs(w.Schedules, in)
	}
	return nil, nil
}

// savedMonitor leaves the credential behind.
func (s *Service) savedMonitor(owner string, in monitorRecord) (*Monitor, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.state[owner]
	if w == nil {
		return nil, nil
	}
	prior, err := savedAs(w.Monitors, in)
	if prior == nil {
		return nil, err
	}
	return &prior.Monitor, nil
}
