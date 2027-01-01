// Package hearth holds the opt-in, single-gateway delivery workspace.
package hearth

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

type JobInput struct {
	Title     string   `json:"title"`
	Outcome   string   `json:"outcome"`
	Bot       string   `json:"bot"`
	Team      string   `json:"team"`
	Formats   []string `json:"formats"`
	Context   string   `json:"context"`
	LocalOnly bool     `json:"localOnly,omitempty"`
}

type Job struct {
	JobInput
	ID       string    `json:"id"`
	Created  time.Time `json:"created"`
	Request  string    `json:"request,omitempty"`
	Ended    time.Time `json:"ended,omitzero"` // stamped by edit
	State    string    `json:"state"`
	Task     string    `json:"task,omitempty"`
	Error    string    `json:"error,omitempty"`
	Artifact string    `json:"artifact,omitempty"`
	Base     int       `json:"base,omitempty"`
	Origin   string    `json:"origin,omitempty"`

	// OwnerWritten marks jobs created by the owner's console or a schedule run; a retry copies it. Absent means shared.
	OwnerWritten bool `json:"owner_written,omitempty"`

	Delivery string     `json:"delivery,omitempty"`
	Replies  []JobReply `json:"replies,omitempty"` // newest last, at most jobReplyLimit
	Number   int        `json:"number,omitempty"`  // per-owner, issued once, never reused

	WorkerLocalOnly bool `json:"workerLocalOnly,omitempty"`
}

// IsLocalOnly includes worker escalation without changing the accepted request input.
func (j Job) IsLocalOnly() bool { return j.LocalOnly || j.WorkerLocalOnly }

type Outcome struct {
	State, Task, Text, Error string
	// LocalOnly reports the worker result's restrictions so the version can be stamped.
	LocalOnly bool
}
type Artifact struct {
	ID       string         `json:"id"`
	Title    string         `json:"title"`
	Team     string         `json:"team"`
	Bot      string         `json:"bot"`
	Approved int            `json:"approved,omitempty"`
	Versions []Version      `json:"versions"`
	Shares   map[string]int `json:"shares,omitempty"`
}
type Version struct {
	Number int       `json:"number"`
	Text   string    `json:"text"`
	Date   time.Time `json:"date"`
	Job    string    `json:"job"`
	Base   int       `json:"base,omitempty"`
	Files  []File    `json:"files"`
	// LocalOnly marks a version produced by a job that required local-only processing.
	LocalOnly bool `json:"localOnly,omitempty"`
}
type File struct {
	Name   string `json:"name"`
	Format string `json:"format"`
	Size   int    `json:"size"`
	Blob   string `json:"blob,omitempty"`
}
type Delivery struct {
	ID       string    `json:"id"`
	Title    string    `json:"title"`
	Kind     string    `json:"kind"`
	Text     string    `json:"text"`
	Bot      string    `json:"bot"`
	Team     string    `json:"team"`
	Date     time.Time `json:"date"`
	Artifact string    `json:"artifact,omitempty"`
	Version  int       `json:"version,omitempty"`
	Job      string    `json:"job,omitempty"`
	Turn     string    `json:"turn,omitempty"`
	Task     string    `json:"task,omitempty"` // task approval ID of the hob turn that posted it
	Read     bool      `json:"read"`
	Archived bool      `json:"archived"`
	// LocalOnly marks a delivery posted from local-only work.
	LocalOnly bool `json:"localOnly,omitempty"`
}
type Preferences struct {
	Sound        bool   `json:"sound"`
	ChecksPaused bool   `json:"checksPaused"`
	QuietStart   string `json:"quietStart"`
	QuietEnd     string `json:"quietEnd"`
	// Timezone is an IANA zone; empty until saved, read as defaultTimezone.
	Timezone string `json:"timezone"`
}

// defaultTimezone is the zone an unset workspace or schedule zone reads as.
const defaultTimezone = "UTC"

// workspaceLocation reads empty as defaultTimezone and refuses "Local", so the server's zone never decides run times.
func workspaceLocation(zone string) (*time.Location, error) {
	if zone == "" {
		zone = defaultTimezone
	}
	if zone == "Local" {
		return nil, errors.New("the server's local zone is not an IANA timezone")
	}
	return time.LoadLocation(zone)
}

// Cadence is how often a schedule runs.
type Cadence string

const (
	CadenceQuick    Cadence = "quick" // sample workshop only, every quickInterval
	CadenceDaily    Cadence = "daily"
	CadenceWeekdays Cadence = "weekdays" // Monday to Friday
	CadenceWeekly   Cadence = "weekly"   // weeklyDay only
	CadenceOnce     Cadence = "once"     // Schedule.Date at Schedule.Time, then completed
	CadenceCustom   Cadence = "custom"   // each day in Schedule.Days
)

type Schedule struct {
	ID      string `json:"id"`
	Request string `json:"request,omitempty"`
	JobInput
	Cadence   Cadence        `json:"cadence"`
	Time      string         `json:"time"`
	Timezone  string         `json:"timezone"`
	Date      string         `json:"date,omitempty"` // CadenceOnce only: time.DateOnly in Timezone
	Days      []time.Weekday `json:"days,omitempty"` // CadenceCustom only: ascending and unique
	Paused    bool           `json:"paused"`
	Next      time.Time      `json:"next"`
	Last      string         `json:"last,omitempty"`
	Status    string         `json:"status,omitempty"`
	Completed time.Time      `json:"completed,omitzero"` // CadenceOnce: when its single run was dispatched or skipped
	History   []ScheduleRun  `json:"history,omitempty"`  // newest at first, at most scheduleHistoryLimit
}

// ScheduleRun is one occurrence of a schedule: when it came due, what happened and the job it queued, if any.
type ScheduleRun struct {
	At      time.Time `json:"at"`
	Outcome string    `json:"outcome"`
	Job     string    `json:"job,omitempty"`
	Manual  bool      `json:"manual,omitempty"`
}

// record keeps History ordered by At, newest first, so a late automatic run lands behind a newer manual one.
// Among equal times the later-recorded run comes first. The oldest beyond scheduleHistoryLimit drop off.
func (a *Schedule) record(run ScheduleRun) {
	i := slices.IndexFunc(a.History, func(r ScheduleRun) bool { return !r.At.After(run.At) })
	if i < 0 {
		i = len(a.History)
	}
	a.History = slices.Insert(a.History, i, run)
	if over := len(a.History) - scheduleHistoryLimit; over > 0 {
		a.History = a.History[:scheduleHistoryLimit]
	}
}

type Monitor struct {
	ID            string        `json:"id"`
	Request       string        `json:"request,omitempty"`
	Name          string        `json:"name"`
	Bot           string        `json:"bot"`
	Team          string        `json:"team"`
	URL           string        `json:"url"`
	Header        string        `json:"header"`
	Protocol      string        `json:"protocol,omitempty"`
	ReadAction    string        `json:"readAction,omitempty"`
	FixAction     string        `json:"fixAction,omitempty"`
	Investigation string        `json:"investigation,omitempty"`
	Field         string        `json:"field"`
	Match         string        `json:"match"`
	FixURL        string        `json:"fixUrl"`
	FixBody       string        `json:"fixBody"`
	Interval      int           `json:"interval"`
	Paused        bool          `json:"paused"`
	Next          time.Time     `json:"next"`
	Last          time.Time     `json:"last"`
	Status        string        `json:"status"`
	History       []CheckRecord `json:"history,omitempty"`
}
type CheckRecord struct {
	At     time.Time `json:"at"`
	Status string    `json:"status"`
}
type monitorRecord struct {
	Monitor
	Key        string `json:"key,omitempty"`
	Identifier string `json:"identifier,omitempty"`
	Seen       string `json:"seen,omitempty"`
	Attempt    string `json:"attempt,omitempty"`
}
type workspace struct {
	Chat        map[string]*sampleTurn    `json:"sampleChat,omitempty"`
	Jobs        map[string]*Job           `json:"jobs"`
	JobReceipts map[string]jobReceipt     `json:"jobReceipts,omitempty"`
	Artifacts   map[string]*Artifact      `json:"artifacts"`
	Deliveries  map[string]*Delivery      `json:"deliveries"`
	Schedules   map[string]*Schedule      `json:"schedules"`
	Monitors    map[string]*monitorRecord `json:"monitors"`
	Notes       map[string]string         `json:"notes"`
	Blobs       map[string][]byte         `json:"blobs,omitempty"`
	Prefs       Preferences               `json:"prefs"`
	Sample      string                    `json:"sample"`
	JobNumber   int                       `json:"jobNumber,omitempty"` // highest job number issued
}

func newWorkspace() *workspace {
	return &workspace{Jobs: map[string]*Job{}, Artifacts: map[string]*Artifact{}, Deliveries: map[string]*Delivery{}, Schedules: map[string]*Schedule{}, Monitors: map[string]*monitorRecord{}, Notes: map[string]string{}, Sample: "healthy"}
}

type Options struct {
	ProposeSkill  func(context.Context, string, string, string) (string, error)
	Validate      func(context.Context, string, JobInput) error
	Submit        func(context.Context, string, Job) error
	Read          func(context.Context, string, Job) (Outcome, error)
	Cancel        func(context.Context, string, Job) error
	ShareAccount  func(string) bool
	AllowedHosts  []string
	FormReads     []string
	FormWrites    []string
	MonitorWrites bool
	MonitorHTTP   *http.Client
	AuthorizeFix  func(context.Context, string, Monitor) error
	Sample        bool

	// LocalOnlyContract gates outcome persistence without rechecking job admission.
	LocalOnlyContract func() error
}
type Service struct {
	mu       sync.Mutex
	cycle    sync.Mutex
	checks   sync.Mutex
	dispatch sync.Mutex // serializes a committed fix with pause and deletion
	state    map[string]*workspace
	last     time.Time
	dir      string
	key      cipher.AEAD
	opts     Options
	initMu   sync.Mutex
	replica  WorkspaceStore
	revision map[string]uint64
	legacy   map[string]*workspace
	loaded   atomic.Bool
	// refreshed is when replicated state was last reread after startup, guarded by mu.
	refreshed time.Time
	// progress is owner -> task or turn key -> latest entry, in memory only, guarded by mu.
	progress map[string]map[string]Progress
	// searching holds owners with a search in flight, guarded by mu.
	searching map[string]struct{}
}

func Open(dir string, opts Options) (*Service, error) {
	s, err := openLocal(dir, opts)
	if err != nil {
		return nil, err
	}
	return s, s.pauseDisabledMonitors()
}

func openLocal(dir string, opts Options) (*Service, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	keyPath := filepath.Join(dir, "workspace.key")
	key, err := os.ReadFile(keyPath)
	if errors.Is(err, os.ErrNotExist) {
		key = make([]byte, 32)
		if _, err = io.ReadFull(rand.Reader, key); err != nil {
			return nil, err
		}
		f, e := os.OpenFile(keyPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return nil, e
		}
		_, err = f.Write(key)
		if err == nil {
			err = f.Sync()
		}
		if e = f.Close(); err == nil {
			err = e
		}
	}
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	s := &Service{dir: dir, key: aead, opts: opts, state: map[string]*workspace{}, revision: map[string]uint64{}}
	b, err := os.ReadFile(filepath.Join(dir, "workspace.enc"))
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	n := aead.NonceSize()
	if len(b) < n {
		return nil, errors.New("hearth: short workspace record")
	}
	p, err := aead.Open(nil, b[:n], b[n:], []byte("hob-hearth-v1"))
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(p, &s.state); err != nil {
		return nil, err
	}
	for _, w := range s.state {
		numberJobs(w)
	}
	return s, nil
}

var errNoChange = errors.New("workspace unchanged")

// edit stages a snapshot, then changes the live copy only after the private
// record has landed. One process owns a directory; there is no cross-node CAS.
func (s *Service) edit(owner string, fn func(*workspace) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := newWorkspace()
	old := s.state[owner]
	if old != nil {
		raw, err := json.Marshal(old)
		if err != nil {
			return err
		}
		if err = json.Unmarshal(raw, w); err != nil {
			return err
		}
	}
	if err := fn(w); err != nil {
		if errors.Is(err, errNoChange) {
			return nil
		}
		return err
	}
	stampEnded(old, w, time.Now().UTC())
	if s.replica != nil {
		return s.saveReplicated(owner, w)
	}
	s.state[owner] = w
	if err := s.save(); err != nil {
		if old == nil {
			delete(s.state, owner)
		} else {
			s.state[owner] = old
		}
		return err
	}
	s.revision[owner]++
	return nil
}

// stampEnded dates each job as it ends; one that ended before the field existed stays undated.
func stampEnded(old, w *workspace, now time.Time) {
	for id, j := range w.Jobs {
		if !terminal(j.State) {
			j.Ended = time.Time{}
			continue
		}
		var prior *Job
		if old != nil {
			prior = old.Jobs[id]
		}
		if j.Ended.IsZero() && (prior == nil || !terminal(prior.State)) {
			j.Ended = now
		}
	}
}

func (s *Service) save() error {
	p, err := json.Marshal(s.state)
	if err != nil {
		return err
	}
	if len(p) > 32<<20 {
		return errors.New("hearth storage is full")
	}
	nonce := make([]byte, s.key.NonceSize())
	if _, err = io.ReadFull(rand.Reader, nonce); err != nil {
		return err
	}
	f, err := os.CreateTemp(s.dir, ".hearth-")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	if _, err = f.Write(s.key.Seal(nonce, nonce, p, []byte("hob-hearth-v1"))); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(s.dir, "workspace.enc"))
}

func newID() string { var b [16]byte; _, _ = rand.Read(b[:]); return hex.EncodeToString(b[:]) }
