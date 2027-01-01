package hearth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

type Snapshot struct {
	CanSaveSkill bool              `json:"canSaveSkill,omitempty"`
	SavesOnce    bool              `json:"savesOnce"`       // schedules and monitors accept a request ID
	FollowsOnce  bool              `json:"followsOnce"`     // report follow-ups accept a request ID
	ChecksNotes  bool              `json:"checksNotes"`     // notes accept the text they replace
	Revision     uint64            `json:"revision,string"` // rises with each save by this owner
	ChatExample  string            `json:"chatExample,omitempty"`
	ChatStarted  bool              `json:"chatStarted,omitempty"` // sample only: the visitor has sent a message
	Jobs         []Job             `json:"jobs"`
	Artifacts    []Artifact        `json:"artifacts"`
	Deliveries   []Delivery        `json:"deliveries"`
	Schedules    []Schedule        `json:"schedules"`
	Monitors     []Monitor         `json:"monitors"`
	Notes        map[string]string `json:"notes"`
	Prefs        Preferences       `json:"prefs"`
	Last         time.Time         `json:"last"`
	Demo         bool              `json:"demo"`
	Hosts        []string          `json:"hosts,omitempty"`
	Progress     []Progress        `json:"progress,omitempty"` // newest first
	Now          time.Time         `json:"now"`                // server time, so "updated Ns ago" ignores client clock skew
}

// SchedulePreview is the schedule as it would be saved and its next previewRunCount runs.
type SchedulePreview struct {
	Schedule
	Runs []time.Time `json:"runs"`
}

func (s *Service) snapshot(owner string) Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := Snapshot{Last: s.last, Demo: s.opts.Sample, Hosts: s.opts.AllowedHosts}
	out.CanSaveSkill = s.opts.ProposeSkill != nil
	out.SavesOnce, out.FollowsOnce, out.ChecksNotes, out.Revision = true, true, true, s.revision[owner]
	if s.opts.Sample {
		out.ChatExample = sampleChatExample
	}
	w := s.state[owner]
	out.Now = time.Now().UTC()
	out.Progress = s.liveProgress(owner, w, out.Now)
	if w == nil {
		return out
	}
	out.Prefs, out.Notes = w.Prefs, w.Notes
	out.ChatStarted = s.opts.Sample && len(w.Chat) > 0
	for _, v := range w.Jobs {
		out.Jobs = append(out.Jobs, *v)
	}
	for _, v := range w.Artifacts {
		out.Artifacts = append(out.Artifacts, *v)
	}
	for _, v := range w.Deliveries {
		out.Deliveries = append(out.Deliveries, *v)
	}
	for _, v := range w.Schedules {
		a := *v
		if !a.Completed.IsZero() {
			a.Next = time.Time{}
		}
		if j := w.Jobs[a.Last]; j != nil && j.Origin == "schedule:"+a.ID && (len(a.History) == 0 || a.History[0].Job == a.Last) {
			switch j.State {
			case "queued", "admitted":
				a.Status = "Queued"
			case "working":
				a.Status = "Running"
			case "waiting":
				a.Status = "Needs approval"
			case "delivered":
				a.Status = "Finished"
			case "failed":
				a.Status = "Failed"
			case "cancelled", "denied":
				a.Status = "Stopped"
			case "uncertain":
				a.Status = "Outcome uncertain"
			}
		}
		out.Schedules = append(out.Schedules, a)
	}
	for _, v := range w.Monitors {
		out.Monitors = append(out.Monitors, v.Monitor)
	}
	sort.Slice(out.Jobs, func(i, j int) bool { return out.Jobs[i].Created.After(out.Jobs[j].Created) })
	sort.Slice(out.Deliveries, func(i, j int) bool { return out.Deliveries[i].Date.After(out.Deliveries[j].Date) })
	sort.Slice(out.Artifacts, func(i, j int) bool {
		return out.Artifacts[i].Versions[len(out.Artifacts[i].Versions)-1].Date.After(out.Artifacts[j].Versions[len(out.Artifacts[j].Versions)-1].Date)
	})
	return out
}

func decode(w http.ResponseWriter, r *http.Request, to any) error {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	d.DisallowUnknownFields()
	if err := d.Decode(to); err != nil {
		return errors.New("invalid or oversized request")
	}
	if d.Decode(new(any)) != io.EOF {
		return errors.New("unexpected request data")
	}
	return nil
}
func respond(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func result(w http.ResponseWriter, value any, err error) {
	if err == nil {
		respond(w, 200, value)
		return
	}
	code := 400
	if errors.Is(err, errNotFound) {
		code = 404
	}
	if errors.Is(err, errConflict) {
		code = 409
	}
	if errors.Is(err, errBusy) {
		code = http.StatusTooManyRequests
	}
	if errors.Is(err, ErrUnconfirmed) {
		code = http.StatusServiceUnavailable
	}
	respond(w, code, map[string]string{"error": err.Error()})
}

// Serve is called only after the transport has checked the session and CSRF.
// The authenticated canonical account is never taken from request data.
func (s *Service) Serve(w http.ResponseWriter, r *http.Request, owner string) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if owner == "" || owner == "anon" || owner == "user:anon" {
		respond(w, 401, map[string]string{"error": "sign in to access your workspace"})
		return
	}
	if err := s.ready(r.Context()); err != nil {
		respond(w, http.StatusServiceUnavailable, map[string]string{"error": "workspace storage is unavailable"})
		return
	}
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/v1/hearth"), "/")
	p := strings.Split(path, "/")
	if r.Method == "GET" {
		if path == "" {
			if s.opts.Sample {
				s.seed(owner)
			}
			result(w, s.snapshot(owner), nil)
			return
		}
		if path == "routine-history" {
			rows, err := s.RoutineHistory(r.Context(), owner)
			if err != nil {
				slog.Warn("routine history read failed", "err", err)
				respond(w, http.StatusServiceUnavailable, map[string]string{"error": "routine history is unavailable"})
				return
			}
			result(w, rows, nil)
			return
		}
		if path == "search" {
			s.search(w, r, owner)
			return
		}
		if len(p) >= 2 && (p[0] == "shared" || p[0] == "artifacts") {
			s.readArtifact(w, owner, p)
			return
		}
	}
	if r.Method != "POST" {
		result(w, nil, errNotFound)
		return
	}
	if len(p) == 2 {
		if p[0] == "teach-skill" {
			s.saveSkill(w, r, owner, p[1])
			return
		}
		if p[0] == "artifacts" {
			s.updateArtifact(w, r, owner, p[1])
			return
		}
		err := s.updateRecord(w, r, owner, p[0], p[1])
		result(w, map[string]bool{"saved": err == nil}, err)
		return
	}
	s.postCollection(w, r, owner, path)
}

// maxDeliveryVersions bounds one group update at the Inbox's own capacity.
const maxDeliveryVersions = maxDeliveries

func (s *Service) updateRecord(w http.ResponseWriter, r *http.Request, owner, kind, id string) error {
	ctx := r.Context()
	var err error
	switch kind {
	case "deliveries":
		var in struct {
			Read, Archived *bool
			// Versions are the group's other deliveries, updated in the same edit so a group never splits.
			Versions []string
		}
		if err = decode(w, r, &in); err == nil && len(in.Versions) > maxDeliveryVersions {
			err = errors.New("too many versions")
		}
		if err == nil {
			err = s.edit(owner, func(w *workspace) error {
				targets := make([]*Delivery, 0, 1+len(in.Versions))
				for _, id := range append([]string{id}, in.Versions...) {
					d := w.Deliveries[id]
					if d == nil {
						return errNotFound
					}
					targets = append(targets, d)
				}
				for _, d := range targets {
					if in.Read != nil {
						d.Read = *in.Read
					}
					if in.Archived != nil {
						d.Archived = *in.Archived
					}
				}
				return nil
			})
		}
	case "jobs":
		var in struct{ Action string }
		if err = decode(w, r, &in); err == nil {
			err = s.jobAction(r, owner, id, in.Action)
		}
	case "schedules":
		var in struct {
			Action string
			JobInput
			Cadence              Cadence
			Time, Timezone, Date string
			Days                 []time.Weekday
		}
		if err = decode(w, r, &in); err == nil {
			edited := Schedule{JobInput: in.JobInput, Cadence: in.Cadence, Time: in.Time, Timezone: in.Timezone, Date: in.Date, Days: in.Days}
			if in.Action == "edit" {
				return s.editSchedule(ctx, owner, id, edited)
			}
			if in.Action == "run" {
				err = s.runSchedule(ctx, owner, id, true)
			} else {
				err = s.edit(owner, func(w *workspace) error {
					a := w.Schedules[id]
					if a == nil {
						return errNotFound
					}
					switch in.Action {
					case "pause":
						a.Paused = true
					case "resume":
						if !a.Completed.IsZero() {
							return errors.New("this one-off schedule has already run")
						}
						n, e := nextTime(*a, time.Now())
						if e != nil {
							return e
						}
						a.Next = n
						a.Paused = false
					case "delete":
						delete(w.Schedules, id)
					default:
						return errors.New("unknown schedule action")
					}
					return nil
				})
			}
		}
	case "monitors":
		return s.updateMonitor(w, r, owner, id)
	default:
		err = errNotFound
	}
	return err
}

func (s *Service) editSchedule(ctx context.Context, owner, id string, edited Schedule) error {
	if err := s.validateJob(ctx, owner, edited.JobInput); err != nil {
		return errors.New("check the job and hob before saving")
	}
	if edited.Cadence == CadenceQuick && !s.opts.Sample {
		return errors.New("quick runs are only available in the test workspace")
	}
	if err := normaliseSchedule(&edited, time.Now()); err != nil {
		return errors.New("check the timing before saving")
	}
	next, err := nextTime(edited, time.Now())
	if err != nil {
		return errors.New("choose a future run time")
	}
	err = s.edit(owner, func(w *workspace) error {
		a := w.Schedules[id]
		if a == nil {
			return errNotFound
		}
		edited.LocalOnly = edited.LocalOnly || a.LocalOnly
		a.JobInput = edited.JobInput
		a.Cadence, a.Time, a.Timezone = edited.Cadence, edited.Time, edited.Timezone
		a.Date, a.Days, a.Next = edited.Date, edited.Days, next
		a.Completed = time.Time{}
		return nil
	})
	if err != nil && !errors.Is(err, errNotFound) {
		slog.Warn("edit schedule failed", "err", err)
		return errors.New("could not save this schedule; try again")
	}
	return err
}

func (s *Service) updateMonitor(w http.ResponseWriter, r *http.Request, owner, id string) error {
	var in struct{ Action string }
	if err := decode(w, r, &in); err != nil {
		return err
	}
	if in.Action == "check" {
		return s.check(r.Context(), owner, id, true)
	}
	if !s.dispatch.TryLock() {
		return errConflict // let the running fix record its receipt first
	}
	defer s.dispatch.Unlock()
	return s.edit(owner, func(w *workspace) error {
		a := w.Monitors[id]
		if a == nil {
			return errNotFound
		}
		if a.Attempt != "" && in.Action != "pause" && in.Action != "delete" {
			return errors.New("inspect the previous fix and recreate the monitor to rearm it")
		}
		switch in.Action {
		case "pause":
			a.Paused = true
		case "resume":
			if a.FixURL != "" && !s.opts.MonitorWrites {
				return errors.New("automatic actions are disabled on this deployment")
			}
			a.Paused = false
			a.Next = time.Now().UTC()
		case "delete":
			delete(w.Monitors, id)
		default:
			return errors.New("unknown monitor action")
		}
		return nil
	})
}

func (s *Service) postCollection(w http.ResponseWriter, r *http.Request, owner, path string) {
	ctx := r.Context()
	var err error
	switch path {
	case "jobs":
		var in struct {
			JobInput
			Request string
		}
		if err = decode(w, r, &in); err == nil {
			j, e := s.create(ctx, owner, in.Request, in.JobInput)
			result(w, j, e)
			return
		}
	case "schedules", "preview-schedule":
		s.createSchedule(w, r, owner, path == "preview-schedule")
		return
	case "monitors", "test-monitor":
		s.createMonitor(w, r, owner, path == "test-monitor")
		return
	case "notes":
		s.saveNote(w, r, owner)
		return
	default:
		err = s.updateSettings(w, r, owner, path)
	}
	result(w, map[string]bool{"saved": err == nil}, err)
}

// saveNote answers with its revision, so a page knows which note is newer.
func (s *Service) saveNote(w http.ResponseWriter, r *http.Request, owner string) {
	var in struct {
		Bot, Team, Text string
		From            *string // the note this one was written over
	}
	err := decode(w, r, &in)
	if err == nil {
		err = s.validateJob(r.Context(), owner, JobInput{Title: "Hob notes", Outcome: "Save notes", Bot: in.Bot, Team: in.Team})
	}
	if len(in.Text) > 4000 {
		err = errors.New("note is too long")
	}
	var saved struct {
		Saved    bool   `json:"saved"`
		Revision uint64 `json:"revision,string"`
	}
	if err == nil {
		err = s.edit(owner, func(w *workspace) error {
			if now := w.Notes[in.Bot]; in.From != nil && now != *in.From && now != in.Text {
				return fmt.Errorf("%w: the saved note changed elsewhere", errConflict)
			}
			w.Notes[in.Bot] = in.Text
			saved.Saved, saved.Revision = true, s.revision[owner]+1
			return nil
		})
	}
	result(w, saved, err)
}

func (s *Service) createSchedule(w http.ResponseWriter, r *http.Request, owner string, preview bool) {
	var in struct {
		JobInput
		Cadence        Cadence
		Time, Timezone string
		Date           string
		Days           []time.Weekday
		Request        string
	}
	if err := decode(w, r, &in); err != nil {
		result(w, nil, err)
		return
	}
	a := Schedule{ID: newID(), Request: in.Request, JobInput: in.JobInput, Cadence: in.Cadence, Time: in.Time, Timezone: in.Timezone, Date: in.Date, Days: in.Days}
	if !preview {
		// A retry gets its schedule back before validation, even if its time has passed since.
		if prior, err := s.savedSchedule(owner, a); prior != nil || err != nil {
			result(w, prior, err)
			return
		}
	}
	if err := s.validateJob(r.Context(), owner, in.JobInput); err != nil {
		result(w, nil, err)
		return
	}
	if in.Cadence == CadenceQuick && !s.opts.Sample {
		result(w, nil, errors.New("quick runs are only available in the test workspace"))
		return
	}
	now := time.Now()
	err := normaliseSchedule(&a, now)
	if err == nil {
		a.Next, err = nextTime(a, now)
	}
	if err != nil {
		result(w, nil, err)
		return
	}
	if preview {
		runs, err := previewRuns(a, now)
		result(w, SchedulePreview{Schedule: a, Runs: runs}, err)
		return
	}
	err = s.edit(owner, func(w *workspace) error {
		prior, err := savedAs(w.Schedules, a)
		if prior != nil {
			a = *prior
			return errNoChange
		}
		if err != nil {
			return err
		}
		if len(w.Schedules) >= 20 {
			return errors.New("schedule limit reached")
		}
		w.Schedules[a.ID] = &a
		return nil
	})
	result(w, a, err)
}

func (s *Service) createMonitor(w http.ResponseWriter, r *http.Request, owner string, test bool) {
	var in struct {
		Monitor
		Key, Identifier string
		Consent         bool
	}
	if err := decode(w, r, &in); err != nil {
		result(w, nil, err)
		return
	}
	m := monitorRecord{
		Name: strings.TrimSpace(in.Name), Bot: in.Bot, Team: in.Team, URL: in.URL,
		Header: in.Header, Protocol: in.Protocol, ReadAction: in.ReadAction, FixAction: in.FixAction,
		Investigation: strings.TrimSpace(in.Investigation), Field: strings.TrimSpace(in.Field), Match: in.Match,
		FixURL: in.FixURL, FixBody: in.FixBody, Interval: in.Interval, ID: newID(), Request: in.Request, Next: time.Now().UTC(),
		Key: in.Key, Identifier: in.Identifier,
	}
	if !test {
		if prior, err := s.savedMonitor(owner, m); prior != nil || err != nil {
			result(w, prior, err)
			return
		}
	}
	if err := s.validateMonitor(&m, in.Consent || test); err != nil {
		result(w, nil, err)
		return
	}
	ctx := r.Context()
	if err := s.validateJob(ctx, owner, JobInput{Title: m.Name, Outcome: "Monitor", Bot: m.Bot, Team: m.Team}); err != nil {
		result(w, nil, err)
		return
	}
	if test {
		v, err := s.observation(ctx, m, owner)
		result(w, map[string]string{"value": v}, err)
		return
	}
	err := s.edit(owner, func(w *workspace) error {
		prior, err := savedAs(w.Monitors, m)
		if prior != nil {
			m = *prior
			return errNoChange
		}
		if err != nil {
			return err
		}
		if len(w.Monitors) >= 12 {
			return errors.New("monitor limit reached")
		}
		w.Monitors[m.ID] = &m
		return nil
	})
	result(w, m.Monitor, err)
}

// preferencesPatch changes only the fields it carries, so two changes made at
// once both land. Pausing source checks has its own request.
type preferencesPatch struct {
	Sound        *bool   `json:"sound"`
	ChecksPaused *bool   `json:"checksPaused"`
	QuietStart   *string `json:"quietStart"`
	QuietEnd     *string `json:"quietEnd"`
	Timezone     *string `json:"timezone"`
}

func (p Preferences) patch() preferencesPatch {
	return preferencesPatch{Sound: &p.Sound, QuietStart: &p.QuietStart, QuietEnd: &p.QuietEnd, Timezone: &p.Timezone}
}

func (p preferencesPatch) apply(prefs *Preferences) error {
	next := *prefs
	if p.Sound != nil {
		next.Sound = *p.Sound
	}
	if p.Timezone != nil {
		if _, err := workspaceLocation(*p.Timezone); err != nil {
			return errors.New("enter an IANA timezone")
		}
		next.Timezone = *p.Timezone
	}
	if p.QuietStart != nil {
		next.QuietStart = *p.QuietStart
	}
	if p.QuietEnd != nil {
		next.QuietEnd = *p.QuietEnd
	}
	if (p.QuietStart != nil || p.QuietEnd != nil) && (next.QuietStart != "" || next.QuietEnd != "") {
		_, start := time.Parse("15:04", next.QuietStart)
		_, end := time.Parse("15:04", next.QuietEnd)
		if start != nil || end != nil || next.QuietStart == next.QuietEnd {
			return errors.New("enter different start and end times, or clear both")
		}
	}
	*prefs = next
	return nil
}

func (s *Service) updateSettings(w http.ResponseWriter, r *http.Request, owner, path string) error {
	var err error
	switch path {
	case "settings":
		// Replaces every preference, as pages from before "preferences" expect.
		var in Preferences
		if err = decode(w, r, &in); err == nil {
			err = s.edit(owner, func(w *workspace) error { return in.patch().apply(&w.Prefs) })
		}
	case "preferences":
		// Its own path, so an older node refuses it and changes nothing.
		var in preferencesPatch
		if err = decode(w, r, &in); err == nil {
			err = s.edit(owner, func(w *workspace) error { return in.apply(&w.Prefs) })
		}
	case "heartbeat":
		var in struct{ Paused bool }
		if err = decode(w, r, &in); err == nil {
			if !s.dispatch.TryLock() {
				return errConflict
			}
			defer s.dispatch.Unlock()
			err = s.edit(owner, func(w *workspace) error { w.Prefs.ChecksPaused = in.Paused; return nil })
		}
	case "sample":
		var in struct{ Value string }
		if !s.opts.Sample {
			err = errNotFound
		} else if err = decode(w, r, &in); err == nil {
			if in.Value != "failure" && in.Value != "healthy" {
				err = errors.New("choose a sample state")
			} else {
				err = s.edit(owner, func(w *workspace) error { w.Sample = in.Value; return nil })
			}
		}
	default:
		err = errNotFound
	}
	return err
}

func (s *Service) readArtifact(w http.ResponseWriter, owner string, p []string) {
	s.mu.Lock()
	var a *Artifact
	var files map[string][]byte
	shared := 0
	if p[0] == "artifacts" {
		if account := s.state[owner]; account != nil {
			a = account.Artifacts[p[1]]
			files = account.Blobs
		}
	} else {
		for _, account := range s.state {
			if candidate := account.Artifacts[p[1]]; candidate != nil && candidate.Shares[owner] > 0 {
				a = candidate
				files = account.Blobs
				shared = candidate.Shares[owner]
				break
			}
		}
	}
	s.mu.Unlock()
	if a == nil {
		result(w, nil, errNotFound)
		return
	}
	if len(p) == 2 {
		if shared > 0 {
			result(w, sharedView(a, shared), nil)
		} else {
			result(w, a, nil)
		}
		return
	}
	if len(p) != 4 {
		result(w, nil, errNotFound)
		return
	}
	i, e := strconv.Atoi(p[2])
	if e != nil || i < 1 || i > len(a.Versions) || shared > 0 && shared != i {
		result(w, nil, errNotFound)
		return
	}
	v := a.Versions[i-1]
	for _, f := range v.Files {
		if f.Format == p[3] {
			b, typ := renderFile(a.Title, v, f.Format)
			if f.Blob != "" {
				b = files[f.Blob]
				typ = attachmentType(f)
				if b == nil {
					result(w, nil, errNotFound)
					return
				}
			}
			w.Header().Set("Content-Type", typ)
			w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": f.Name}))
			_, _ = w.Write(b)
			return
		}
	}
	result(w, nil, errNotFound)
}

// sharedArtifact is all that someone given access may read of a report.
type sharedArtifact struct {
	ID       string          `json:"id"`
	Title    string          `json:"title"`
	Versions []sharedVersion `json:"versions"`
}
type sharedVersion struct {
	Number int          `json:"number"`
	Text   string       `json:"text"`
	Files  []sharedFile `json:"files"`
}
type sharedFile struct {
	Name   string `json:"name"`
	Format string `json:"format"`
	Size   int    `json:"size"`
}

func sharedView(a *Artifact, version int) sharedArtifact {
	v := a.Versions[version-1]
	files := make([]sharedFile, 0, len(v.Files))
	for _, f := range v.Files {
		files = append(files, sharedFile{Name: f.Name, Format: f.Format, Size: f.Size})
	}
	return sharedArtifact{ID: a.ID, Title: a.Title, Versions: []sharedVersion{{Number: v.Number, Text: v.Text, Files: files}}}
}

type artifactAction struct {
	Action, Text, Bot, Account string
	Version, Expected          int
	Request                    string // a follow-up's own ID, so a repeat starts nothing
}

// updateArtifact answers a follow-up with the job it started.
func (s *Service) updateArtifact(w http.ResponseWriter, r *http.Request, owner, id string) {
	var in artifactAction
	err := decode(w, r, &in)
	var out struct {
		Saved bool `json:"saved"`
		Job   *Job `json:"job,omitempty"`
	}
	if err == nil {
		out.Job, err = s.changeArtifact(r, owner, id, in)
	}
	out.Saved = err == nil
	result(w, out, err)
}

// changeArtifact returns the job a follow-up started, otherwise nil.
func (s *Service) changeArtifact(r *http.Request, owner, id string, in artifactAction) (*Job, error) {
	var started *Job
	err := s.edit(owner, func(w *workspace) error {
		a := w.Artifacts[id]
		if a == nil {
			return errNotFound
		}
		if in.Action == "revoke" {
			delete(a.Shares, in.Account)
			return nil
		}
		if in.Version < 1 || in.Version > len(a.Versions) {
			return errNotFound
		}
		switch in.Action {
		case "approve":
			if in.Expected != a.Approved {
				return errConflict
			}
			a.Approved = in.Version
		case "share":
			if a.Approved != in.Version || s.opts.ShareAccount == nil || !s.opts.ShareAccount(in.Account) || in.Account == owner {
				return errors.New("use an enrolled account and an approved revision")
			}
			if a.Shares == nil {
				a.Shares = map[string]int{}
			}
			a.Shares[in.Account] = in.Version
		case "revise", "handoff":
			job, repeated, err := s.followUp(r.Context(), w, owner, id, in)
			if err != nil {
				return err
			}
			started = job
			if repeated {
				return errNoChange
			}
		default:
			return errors.New("unknown artifact action")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return started, nil
}

// followUp queues new work on a version, or finds the job a repeat already started.
func (s *Service) followUp(ctx context.Context, w *workspace, owner, id string, in artifactAction) (job *Job, repeated bool, err error) {
	a := w.Artifacts[id]
	v := a.Versions[in.Version-1]
	if strings.TrimSpace(in.Text) == "" || len(in.Text) > 4000 {
		return nil, false, errors.New("describe the work in 4,000 characters or fewer")
	}
	b := a.Bot
	if in.Action == "handoff" {
		b = in.Bot
	}
	producer := w.Jobs[v.Job]
	localOnly := v.LocalOnly || (producer != nil && producer.IsLocalOnly())
	origin := in.Action + ":" + id
	j := Job{ID: followUpID(origin, in.Version, b, in.Text), Created: time.Now().UTC(), State: "queued", Origin: origin, Title: a.Title, Outcome: in.Text, Bot: b, Team: a.Team, Context: trimBytes(v.Text, 20000), LocalOnly: localOnly, Request: in.Request}
	for _, f := range v.Files {
		if f.Format == "pdf" || f.Format == "csv" || f.Format == "md" {
			j.Formats = append(j.Formats, f.Format)
		}
	}
	if in.Action == "revise" {
		j.Artifact, j.Base = id, in.Version
	}
	// Asked before validation, as the hob may have gone off duty since.
	prior, err := followedUp(w, j)
	if err != nil {
		return nil, false, err
	}
	if prior != nil {
		return prior, true, nil
	}
	if in.Action == "revise" {
		for _, prior := range w.Jobs {
			if prior.Artifact == id && !terminal(prior.State) {
				return nil, false, errConflict
			}
		}
	} else {
		j.Title = "Follow-up: " + a.Title
	}
	if err := s.validateJob(ctx, owner, j.JobInput); err != nil {
		return nil, false, err
	}
	if err := queue(w, j); err != nil {
		return nil, false, err
	}
	if j.Request != "" {
		tidyReceipts(w, j.Created)
		if len(w.JobReceipts) >= jobReceiptLimit {
			return nil, false, errReceiptsFull
		}
		keepReceipt(w, &j, whileKept)
	}
	return w.Jobs[j.ID], false, nil
}

func trimBytes(v string, n int) string {
	if len(v) <= n {
		return v
	}
	return strings.ToValidUTF8(v[:n], "")
}
func (s *Service) jobAction(r *http.Request, owner, id, action string) error {
	// Serialize cancellation against the heartbeat's submit/read sequence.
	if !s.cycle.TryLock() {
		return errConflict
	}
	defer s.cycle.Unlock()
	s.mu.Lock()
	account := s.state[owner]
	var j *Job
	if account != nil {
		j = account.Jobs[id]
	}
	s.mu.Unlock()
	if j == nil {
		return errNotFound
	}
	if action == "retry" {
		if j.State != "cancelled" && j.State != "failed" && j.State != "denied" {
			return errConflict
		}
		input := j.JobInput
		input.LocalOnly = j.IsLocalOnly()
		if err := s.validateJob(r.Context(), owner, input); err != nil {
			return err
		}
		return s.edit(owner, func(w *workspace) error {
			next := *j
			next.ID = newID()
			next.State = "queued"
			next.Error = ""
			next.Task = ""
			next.Delivery = ""
			next.Created = time.Now().UTC()
			next.Origin = "retry:" + id
			if j.Base == 0 {
				next.Artifact = ""
			}
			return queue(w, next)
		})
	}
	if action == "cancel" && !terminal(j.State) {
		if j.State != "queued" && s.opts.Cancel != nil {
			if err := s.opts.Cancel(r.Context(), owner, *j); err != nil {
				return err
			}
		}
	}
	return s.edit(owner, func(w *workspace) error {
		a := w.Jobs[id]
		if a == nil || terminal(a.State) {
			return errConflict
		}
		switch action {
		case "cancel":
			if a.State != "queued" && s.opts.Cancel != nil {
				a.State = "working"
			} else {
				a.State = "cancelled"
			}
		case "approve", "deny":
			// Only the sample workshop's own request is answered in one click; a real task is decided through its task approval.
			if !s.opts.Sample || a.State != "waiting" || a.Task != "sample" {
				return errConflict
			}
			if action == "approve" {
				a.State = "working"
				a.Task = "sample-approved"
			} else {
				a.State = "denied"
			}
		default:
			return errors.New("unknown job action")
		}
		return nil
	})
}
