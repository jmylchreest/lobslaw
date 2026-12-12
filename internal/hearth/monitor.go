package hearth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

func (s *Service) source(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err == nil && s.opts.Sample && (raw == "sample://status" || raw == "sample://reset") {
		return u, nil
	}
	if err != nil || len(raw) > 1500 || u.Scheme != "https" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || (u.Port() != "" && u.Port() != "443") || !slices.Contains(s.opts.AllowedHosts, strings.ToLower(u.Hostname())) {
		return nil, errors.New("use an HTTPS endpoint on a host enabled by the deployment; place credentials in the key field")
	}
	return u, nil
}

func (s *Service) validateMonitor(m *monitorRecord, consent bool) error {
	if m.Name == "" || len(m.Name) > 160 || m.Bot == "" || m.Field == "" || len(m.Field) > 120 || len(m.Match) > 250 || len(m.Key) > 2048 || len(m.Identifier) > 128 || len(m.Investigation) > 2000 || strings.ContainsAny(m.Key, "\r\n") || m.Interval < 1 || m.Interval > 1440 {
		return errors.New("enter a name, a hob, a JSON field and an interval of 1–1440 minutes")
	}
	u, err := s.source(m.URL)
	if err != nil {
		return err
	}
	if u.Scheme == "sample" && m.URL != "sample://status" {
		return errors.New("use sample://status for the demo read")
	}
	if m.Header != "" && m.Header != "Authorization" && m.Header != "X-API-Key" {
		return errors.New("choose Authorization or X-API-Key")
	}
	if m.Protocol != "" && m.Protocol != "form" {
		return errors.New("unsupported connection protocol")
	}
	if m.Protocol == "form" && (m.Identifier == "" || m.Key == "" || !slices.Contains(s.opts.FormReads, m.ReadAction)) {
		return errors.New("form API requires an identifier, secret, and an operator-enabled read action")
	}
	return s.validateMonitorFix(m, u, consent)
}

func (s *Service) validateMonitorFix(m *monitorRecord, u *url.URL, consent bool) error {
	if m.FixURL != "" {
		if !s.opts.MonitorWrites {
			return errors.New("automatic actions are disabled on this deployment")
		}
		if !consent || m.Match == "" {
			return errors.New("confirm the exact fix and enter a trigger value")
		}
		f, err := s.source(m.FixURL)
		if err != nil || f.Hostname() != u.Hostname() && u.Scheme != "sample" || f.Scheme != u.Scheme || f.Scheme == "sample" && m.FixURL != "sample://reset" {
			return errors.New("the fix must use the same allowed connection")
		}
		if len(m.FixBody) > 4096 || !json.Valid([]byte(m.FixBody)) {
			return errors.New("enter a valid JSON fix body (at most 4 KB)")
		}
		if m.Protocol == "form" && !slices.Contains(s.opts.FormWrites, m.FixAction) {
			return errors.New("the form API fix action is not enabled on this deployment")
		}
	}
	return nil
}

func (s *Service) external(ctx context.Context, m monitorRecord, write bool) (map[string]any, error) {
	if s.opts.MonitorHTTP == nil || s.opts.MonitorHTTP.Transport == nil {
		return nil, errors.New("monitor egress is unavailable")
	}
	if write && !s.opts.MonitorWrites {
		return nil, errors.New("automatic actions are disabled")
	}
	raw, method, body := m.URL, http.MethodGet, ""
	contentType := ""
	if write {
		raw, method, body = m.FixURL, http.MethodPost, m.FixBody
		contentType = "application/json"
	}
	if m.Protocol == "form" {
		action, allowed := m.ReadAction, s.opts.FormReads
		if write {
			action, allowed = m.FixAction, s.opts.FormWrites
		}
		if !slices.Contains(allowed, action) {
			return nil, errors.New("form action is not enabled")
		}
		form := url.Values{}
		if write {
			var fields map[string]string
			if json.Unmarshal([]byte(m.FixBody), &fields) != nil {
				return nil, errors.New("form parameters must be strings")
			}
			for k, v := range fields {
				form.Set(k, v)
			}
		}
		form.Set("action", action)
		form.Set("identifier", m.Identifier)
		form.Set("secret", m.Key)
		form.Set("responsetype", "json")
		method, body, contentType = http.MethodPost, form.Encode(), "application/x-www-form-urlencoded"
	}
	u, err := s.source(raw)
	if err != nil || u.Scheme != "https" {
		return nil, errors.New("source is not configured")
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), strings.NewReader(body))
	if err != nil {
		return nil, errors.New("invalid source request")
	}
	req.Header.Set("Accept", "application/json")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if m.Key != "" && m.Protocol != "form" {
		h := m.Header
		if h == "" {
			h = "Authorization"
		}
		req.Header.Set(h, m.Key)
	}
	client := *s.opts.MonitorHTTP
	client.Timeout = 6 * time.Second
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := client.Do(req)
	if err != nil {
		return nil, errors.New("could not reach the source")
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, fmt.Errorf("source returned HTTP %d", res.StatusCode)
	}
	if write && m.Protocol != "form" {
		return nil, nil
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, 65537))
	if err != nil || len(b) > 65536 {
		return nil, errors.New("response is too large or could not be read")
	}
	var obj map[string]any
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if err = d.Decode(&obj); err != nil {
		return nil, errors.New("expected a JSON object")
	}
	if m.Protocol == "form" && obj["result"] != "success" {
		return nil, errors.New("the API did not return a successful result")
	}
	return obj, nil
}

func (s *Service) observation(ctx context.Context, m monitorRecord, owner string) (string, error) {
	if s.opts.Sample && m.URL == "sample://status" {
		s.mu.Lock()
		defer s.mu.Unlock()
		if w := s.state[owner]; w != nil {
			return w.Sample, nil
		}
		return "healthy", nil
	}
	obj, err := s.external(ctx, m, false)
	if err != nil {
		return "", err
	}
	var v any = obj
	for key := range strings.SplitSeq(m.Field, ".") {
		nested, ok := v.(map[string]any)
		if !ok {
			return "", errors.New("JSON field not found")
		}
		v, ok = nested[key]
		if !ok {
			return "", errors.New("JSON field not found")
		}
	}
	switch v.(type) {
	case string, bool, json.Number:
	default:
		return "", errors.New("field must contain a string, boolean, or number")
	}
	value := fmt.Sprint(v)
	if len(value) > 250 || m.Key != "" && strings.Contains(value, m.Key) || m.Identifier != "" && strings.Contains(value, m.Identifier) {
		return "", errors.New("field value is not safe to report")
	}
	return value, nil
}

const alertsFull = "Monitor checks are waiting for space. Archive inbox items to resume."

// Keep the receipt in the same edit as the observation or fix. Replaying
// delivery must never run an investigation or an external write again.
func addMonitorAlert(w *workspace, d Delivery) {
	if !addDelivery(w, d) {
		w.PendingAlerts = append(w.PendingAlerts, d)
	}
}

func deliverPendingAlerts(w *workspace) {
	for len(w.PendingAlerts) > 0 && addDelivery(w, w.PendingAlerts[0]) {
		w.PendingAlerts = w.PendingAlerts[1:]
	}
}

func (s *Service) check(ctx context.Context, owner, id string, manual bool) error {
	if !s.checks.TryLock() {
		return errConflict
	}
	defer s.checks.Unlock()
	s.mu.Lock()
	w := s.state[owner]
	var m *monitorRecord
	if w != nil {
		m = w.Monitors[id]
	}
	s.mu.Unlock()
	if m == nil {
		return errNotFound
	}
	// Checks are serialized and each produces at most one alert. Reserve
	// room before reading or acting, even if the inbox fills during a call.
	if len(w.PendingAlerts) >= maxDeliveries {
		return errors.New(alertsFull)
	}
	if m.Attempt != "" {
		if m.Paused {
			return nil
		}
		return s.edit(owner, func(w *workspace) error {
			a := w.Monitors[id]
			if a == nil {
				return errNotFound
			}
			a.Paused = true
			a.Status = "Previous fix outcome uncertain; inspect the source before resuming"
			addMonitorAlert(w, Delivery{ID: a.Attempt, Title: a.Name, Kind: "update", Bot: a.Bot, Team: a.Team, Text: a.Status, Date: time.Now().UTC()})
			return nil
		})
	}
	if m.FixURL != "" && !s.opts.MonitorWrites {
		return s.pauseDisabledOwner(owner)
	}
	if m.Paused || (!manual && m.Next.After(time.Now())) {
		return nil
	}
	if err := s.validateJob(ctx, owner, JobInput{Title: m.Name, Outcome: "Monitor", Bot: m.Bot, Team: m.Team}); err != nil {
		return err
	}
	value, readErr := s.observation(ctx, *m, owner)
	attempt, err := s.recordObservation(owner, id, m, value, readErr)
	if err != nil || attempt == "" {
		return err
	}
	return s.applyMonitorFix(ctx, owner, id, m, value, attempt)
}

func (s *Service) recordObservation(owner, id string, m *monitorRecord, value string, readErr error) (string, error) {
	now := time.Now().UTC()
	attempt := ""
	err := s.edit(owner, func(w *workspace) error {
		a := w.Monitors[id]
		if a == nil || a.Paused || a.Last != m.Last || a.Attempt != "" {
			return errConflict
		}
		a.Last = now
		a.Next = now.Add(time.Duration(a.Interval) * time.Minute)
		defer func() {
			a.History = append(a.History, CheckRecord{At: now, Status: a.Status})
			if len(a.History) > 20 {
				a.History = a.History[len(a.History)-20:]
			}
		}()
		if readErr != nil {
			msg := readErr.Error()
			if a.Status != msg {
				addMonitorAlert(w, Delivery{ID: newID(), Title: a.Name, Text: msg, Kind: "update", Bot: a.Bot, Team: a.Team, Date: now})
			}
			a.Status = msg
			return nil
		}
		changed := a.Seen != "" && a.Seen != value
		matches := a.Match == "" || a.Match == value
		initialMatch := a.Seen == "" && a.Match != "" && matches
		a.Seen = value
		a.Status = "Checked: " + value
		if (changed || initialMatch) && matches {
			if a.FixURL != "" {
				attempt = newID()
				a.Attempt = attempt
				a.Status = "Applying the configured fix"
			} else {
				addMonitorAlert(w, Delivery{ID: newID(), Title: a.Name, Text: "The monitored field **" + a.Field + "** is now: " + value, Kind: "update", Bot: a.Bot, Team: a.Team, Date: now})
			}
			if a.Investigation != "" && a.FixURL == "" {
				j := Job{ID: newID(), Title: a.Name, Outcome: a.Investigation, Bot: a.Bot, Team: a.Team, Context: "Observed field " + a.Field + ": " + value, Formats: []string{"pdf", "csv"}, Created: now, State: "queued", Origin: "monitor:" + id}
				if e := queue(w, j); e != nil {
					a.Status = "Changed; investigation could not be queued"
				}
			}
		}
		return nil
	})
	return attempt, err
}

func (s *Service) applyMonitorFix(ctx context.Context, owner, id string, m *monitorRecord, value, attempt string) error {
	if !s.opts.MonitorWrites {
		return s.blockFix(owner, id, attempt, writesDisabled)
	}
	if err := s.validateJob(ctx, owner, JobInput{Title: m.Name, Outcome: "Apply monitor action", Bot: m.Bot, Team: m.Team}); err != nil {
		return s.blockFix(owner, id, attempt, "The account or hob no longer has access.")
	}
	if !s.opts.Sample && (s.opts.AuthorizeFix == nil || s.opts.AuthorizeFix(ctx, owner, m.Monitor) != nil) {
		return s.blockFix(owner, id, attempt, "Automatic action blocked by policy. Inspect the rule and resume when ready.")
	}
	// Authorization may block. A pause/delete that won while we were
	// waiting must prevent dispatch. Once we commit to dispatch, hold the
	// lock through receipt persistence so the user cannot delete it mid-flight.
	s.dispatch.Lock()
	defer s.dispatch.Unlock()
	s.mu.Lock()
	w := s.state[owner]
	current := w.Monitors[id]
	ready := current != nil && current.Attempt == attempt && !current.Paused && !w.Prefs.ChecksPaused
	s.mu.Unlock()
	if !ready {
		return s.blockFix(owner, id, attempt, "Automatic action cancelled before dispatch.")
	}
	return s.dispatchMonitorFix(ctx, owner, id, m, value, attempt)
}

func (s *Service) dispatchMonitorFix(ctx context.Context, owner, id string, m *monitorRecord, value, attempt string) error {
	var err error
	if s.opts.Sample && m.FixURL == "sample://reset" {
		err = s.edit(owner, func(w *workspace) error { w.Sample = "healthy"; return nil })
	} else {
		_, err = s.external(ctx, *m, true)
	}
	observed, verified := value, false
	var msg string
	if err != nil {
		msg = "Fix outcome uncertain: " + err.Error()
	} else if after, e := s.observation(ctx, *m, owner); e == nil && after != value {
		observed, verified = after, true
		msg = "Fix verified. Observed: " + after
	} else {
		msg = "Source accepted the fix, but the monitored value did not verify a change."
	}
	return s.edit(owner, func(w *workspace) error {
		a := w.Monitors[id]
		if a == nil || a.Attempt != attempt {
			return errConflict
		}
		a.Status = msg
		if len(a.History) > 0 {
			a.History[len(a.History)-1].Status = msg
		}
		if verified {
			a.Seen = observed
			a.Attempt = ""
		} else {
			a.Paused = true
		}
		addMonitorAlert(w, Delivery{ID: attempt, Title: a.Name, Text: msg, Kind: "update", Bot: a.Bot, Team: a.Team, Date: time.Now().UTC()})
		return nil
	})
}

const writesDisabled = "Automatic actions are disabled on this deployment."

func (s *Service) blockFix(owner, id, attempt, msg string) error {
	return s.edit(owner, func(w *workspace) error {
		a := w.Monitors[id]
		if a == nil || a.Attempt != attempt {
			return errNoChange
		}
		a.Attempt = ""
		a.Paused = true
		a.Status = msg
		addMonitorAlert(w, Delivery{ID: attempt, Title: a.Name, Kind: "update", Bot: a.Bot, Team: a.Team, Text: msg, Date: time.Now().UTC()})
		return nil
	})
}

func (s *Service) pauseDisabledMonitors() error {
	if s.opts.MonitorWrites {
		return nil
	}
	for owner := range s.state {
		if err := s.pauseDisabledOwner(owner); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) pauseDisabledOwner(owner string) error {
	return s.edit(owner, func(w *workspace) error {
		changed := false
		for _, monitor := range w.Monitors {
			if monitor.FixURL != "" && monitor.Attempt == "" && (!monitor.Paused || monitor.Status != writesDisabled) {
				monitor.Paused, monitor.Status, changed = true, writesDisabled, true
			}
		}
		if !changed {
			return errNoChange
		}
		return nil
	})
}
