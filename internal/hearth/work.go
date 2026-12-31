package hearth

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
)

var errNotFound = errors.New("record not found")

// maxDeliveries is how many deliveries one workspace keeps.
const maxDeliveries = 500

var errConflict = errors.New("the record changed; reload and try again")

const (
	jobLimit        = 200
	jobReceiptLimit = 2048
	jobReceiptTTL   = 30 * 24 * time.Hour
)

// A compact receipt protects an accepted request after its job is pruned.
// Keep it for 30 days from eviction; never evict a live receipt to make room.
type jobReceipt struct {
	JobID   string    `json:"job"`
	Expires time.Time `json:"expires"`
}

// whileKept dates a live follow-up's receipt, since older nodes never write one.
var whileKept = time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)

var errReceiptsFull = errors.New("workspace request history is full; retry after older receipts expire")

// orphaned is the undated receipt of a follow-up an older node pruned.
func orphaned(w *workspace, receipt jobReceipt) bool {
	return receipt.Expires.Equal(whileKept) && w.Jobs[receipt.JobID] == nil
}

// tidyReceipts drops expired receipts and dates orphaned ones.
func tidyReceipts(w *workspace, now time.Time) {
	for request, receipt := range w.JobReceipts {
		switch {
		case !now.Before(receipt.Expires):
			delete(w.JobReceipts, request)
		case orphaned(w, receipt):
			w.JobReceipts[request] = jobReceipt{JobID: receipt.JobID, Expires: now.Add(jobReceiptTTL)}
		}
	}
}

func keepReceipt(w *workspace, j *Job, expires time.Time) {
	if w.JobReceipts == nil {
		w.JobReceipts = make(map[string]jobReceipt)
	}
	w.JobReceipts[j.Request] = jobReceipt{JobID: j.ID, Expires: expires}
}

func validateJob(in JobInput) error {
	if strings.TrimSpace(in.Title) == "" || len(in.Title) > 180 || strings.TrimSpace(in.Outcome) == "" || len(in.Outcome) > 12000 || in.Bot == "" || len(in.Bot) > 80 || len(in.Team) > 80 || len(in.Context) > 28000 {
		return errors.New("give the job a title, an outcome and a hob; check the input length")
	}
	if len(in.Formats) > 3 {
		return errors.New("too many output formats")
	}
	for i, f := range in.Formats {
		if (f != "pdf" && f != "csv" && f != "md") || strings.Contains(strings.Join(in.Formats[:i], ","), f) {
			return errors.New("invalid or repeated output format")
		}
	}
	return nil
}

func (s *Service) validateJob(ctx context.Context, owner string, in JobInput) error {
	if err := validateJob(in); err != nil {
		return err
	}
	if s.opts.Validate != nil {
		return s.opts.Validate(ctx, owner, in)
	}
	return nil
}

func queue(w *workspace, j Job) error {
	if len(w.Jobs) >= jobLimit {
		if err := pruneJobs(w, time.Now().UTC()); err != nil {
			return err
		}
	}
	w.JobNumber++
	j.Number = w.JobNumber
	w.Jobs[j.ID] = &j
	return nil
}

// numberJobs gives jobs saved before numbering one in start order, after every number already issued.
func numberJobs(w *workspace) {
	var missing []*Job
	for _, j := range w.Jobs {
		if j.Number == 0 {
			missing = append(missing, j)
		}
		w.JobNumber = max(w.JobNumber, j.Number)
	}
	slices.SortFunc(missing, func(a, b *Job) int { return cmp.Or(a.Created.Compare(b.Created), cmp.Compare(a.ID, b.ID)) })
	for _, j := range missing {
		w.JobNumber++
		j.Number = w.JobNumber
	}
}

func pruneJobs(w *workspace, now time.Time) error {
	// Reclaim old terminal history, leaving active runs, report versions,
	// deliveries and each schedule's last-run link intact.
	pinned := make(map[string]bool, len(w.Schedules))
	for _, a := range w.Schedules {
		pinned[a.Last] = true
	}
	old := make([]*Job, 0)
	for _, prior := range w.Jobs {
		if terminal(prior.State) && !pinned[prior.ID] {
			old = append(old, prior)
		}
	}
	n := len(w.Jobs) - jobLimit + 1
	if len(old) < n {
		return errors.New("workspace job limit reached")
	}
	slices.SortFunc(old, func(a, b *Job) int {
		if c := a.Created.Compare(b.Created); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	tidyReceipts(w, now)
	remaining := jobReceiptLimit - len(w.JobReceipts)
	var evict []*Job
	for _, prior := range old {
		if _, kept := w.JobReceipts[prior.Request]; prior.asked() && !kept {
			if remaining == 0 {
				continue
			}
			remaining--
		}
		evict = append(evict, prior)
		if len(evict) == n {
			break
		}
	}
	if len(evict) < n {
		return errReceiptsFull
	}
	for _, prior := range evict {
		if prior.asked() {
			keepReceipt(w, prior, now.Add(jobReceiptTTL))
		}
		delete(w.Jobs, prior.ID)
	}
	return nil
}

func (s *Service) create(ctx context.Context, owner, request string, in JobInput) (Job, error) {
	if strings.TrimSpace(request) == "" || len(request) > 96 {
		return Job{}, errors.New("request ID is required")
	}
	// A retry gets its job back before validation, even if the hob has gone off duty since.
	s.mu.Lock()
	prior, err := accepted(s.state[owner], request, in, time.Now().UTC())
	s.mu.Unlock()
	if err != nil {
		return Job{}, err
	}
	if prior != nil {
		return *prior, nil
	}
	if err := s.validateJob(ctx, owner, in); err != nil {
		return Job{}, err
	}
	j := Job{ID: newID(), JobInput: in, Request: request, Created: time.Now().UTC(), State: "queued", OwnerWritten: true}
	err = s.edit(owner, func(w *workspace) error {
		prior, err := accepted(w, request, in, j.Created)
		if prior != nil {
			j = *prior
			return errNoChange
		}
		if err != nil {
			return err
		}
		if err := queue(w, j); err != nil {
			return err
		}
		j.Number = w.Jobs[j.ID].Number
		return nil
	})
	return j, err
}

// accepted is the job a request was already accepted as, or a conflict when the request is reused for other work.
func accepted(w *workspace, request string, in JobInput, now time.Time) (*Job, error) {
	if w == nil {
		return nil, nil
	}
	if err := pruned(w, request, now); err != nil {
		return nil, err
	}
	for _, prior := range w.Jobs {
		if prior.asked() && prior.Request == request {
			a, _ := json.Marshal(prior.JobInput)
			b, _ := json.Marshal(in)
			if prior.Origin != "" || !bytes.Equal(a, b) {
				return nil, fmt.Errorf("%w: this request already started HOB-%d", errConflict, prior.Number)
			}
			return prior, nil
		}
	}
	return nil, nil
}

// pruned refuses a request whose job has since been cleared away.
func pruned(w *workspace, request string, now time.Time) error {
	if receipt, ok := w.JobReceipts[request]; ok && w.Jobs[receipt.JobID] == nil && now.Before(receipt.Expires) {
		return fmt.Errorf("%w: request already accepted as job %s; its job history has been pruned", errConflict, receipt.JobID)
	}
	return nil
}

// asked is false for a request that Start again only copied.
func (j *Job) asked() bool { return j.Request != "" && !strings.HasPrefix(j.Origin, "retry:") }

// askedAt is where a follow-up's job ID stops being random and says what was asked.
const askedAt = 16

// followUpID ends in a digest of what was asked, which older nodes keep.
func followUpID(origin string, version int, bot, text string) string {
	asked, _ := json.Marshal([]any{origin, version, bot, text})
	sum := sha256.Sum256(asked)
	return newID()[:askedAt] + hex.EncodeToString(sum[:8])
}

// followedUp is the job a repeated follow-up already started.
func followedUp(w *workspace, j Job) (*Job, error) {
	if j.Request == "" {
		return nil, nil
	}
	if len(j.Request) > 96 {
		return nil, errors.New("request ID is too long")
	}
	if err := pruned(w, j.Request, j.Created); err != nil {
		return nil, err
	}
	for _, prior := range w.Jobs {
		if !prior.asked() || prior.Request != j.Request {
			continue
		}
		if !strings.HasSuffix(prior.ID, j.ID[askedAt:]) {
			return nil, fmt.Errorf("%w: this request already started HOB-%d", errConflict, prior.Number)
		}
		return prior, nil
	}
	return nil, nil
}

func terminal(state string) bool {
	switch state {
	case "delivered", "failed", "cancelled", "denied", "uncertain":
		return true
	}
	return false
}

func addDelivery(w *workspace, d Delivery) {
	if len(w.Deliveries) >= maxDeliveries {
		var oldest *Delivery
		for _, entry := range w.Deliveries {
			if entry.Archived && (oldest == nil || entry.Date.Before(oldest.Date)) {
				oldest = entry
			}
		}
		if oldest != nil {
			delete(w.Deliveries, oldest.ID)
		}
	}
	if len(w.Deliveries) < 500 {
		w.Deliveries[d.ID] = &d
	}
}

func (s *Service) stepJob(ctx context.Context, owner string, j Job) {
	// The same stable job ID is sent on restart or an uncertain admission.
	if j.State == "queued" {
		if s.opts.Submit == nil {
			return
		}
		if err := s.opts.Submit(ctx, owner, j); err != nil {
			const pending = "Could not submit to the worker yet."
			if j.Error == pending {
				return
			}
			_ = s.edit(owner, func(w *workspace) error {
				if r := w.Jobs[j.ID]; r != nil && r.State == "queued" {
					r.Error = pending
					return nil
				}
				return errNoChange
			})
			return
		}
		if err := s.edit(owner, func(w *workspace) error {
			if r := w.Jobs[j.ID]; r != nil && r.State == "queued" {
				r.State = "working"
				r.Error = ""
				return nil
			}
			return errNoChange
		}); err != nil {
			return
		}
		j.State, j.Error = "working", ""
	}
	o, ok := s.readJobOutcome(ctx, owner, j)
	if !ok {
		return
	}
	if o.State != "done" && o.State == j.State && o.Task == j.Task && o.Error == j.Error && (!o.LocalOnly || j.WorkerLocalOnly) {
		return
	}
	_ = s.edit(owner, func(w *workspace) error {
		r := w.Jobs[j.ID]
		if r == nil || terminal(r.State) {
			return errNoChange
		}
		// A local-only outcome marks the job too, so chat refuses its report afterwards.
		r.WorkerLocalOnly = r.WorkerLocalOnly || o.LocalOnly
		r.State, r.Task, r.Error = o.State, o.Task, o.Error
		if o.State != "done" {
			if terminal(o.State) {
				addDelivery(w, Delivery{ID: r.ID, Title: r.Title, Kind: "job", Text: "The job ended: " + o.State, Bot: r.Bot, Team: r.Team, Date: time.Now().UTC(), Job: r.ID})
			}
			return nil
		}
		if strings.TrimSpace(o.Text) == "" {
			r.State = "failed"
			r.Error = "The worker did not return a report."
			return nil
		}
		if len(o.Text) > 128<<10 {
			r.State = "failed"
			r.Error = "The report exceeds the workspace size limit. Inspect the result in the hob's conversation."
			return nil
		}
		a := w.Artifacts[r.Artifact]
		if a == nil {
			a = &Artifact{ID: r.ID, Title: r.Title, Bot: r.Bot, Team: r.Team}
			w.Artifacts[a.ID] = a
		}
		if len(a.Versions) >= 20 {
			r.State = "failed"
			r.Error = "This artifact reached its version limit."
			return nil
		}
		v := Version{Number: len(a.Versions) + 1, Text: o.Text, Date: time.Now().UTC(), Job: r.ID, Base: r.Base, Files: []File{}, LocalOnly: r.IsLocalOnly()}
		for _, format := range r.Formats {
			b, _ := renderFile(a.Title, v, format)
			if w.Blobs == nil {
				w.Blobs = map[string][]byte{}
			}
			key := r.ID + "-" + format
			w.Blobs[key] = b
			v.Files = append(v.Files, File{Name: "report." + format, Format: format, Size: len(b), Blob: key})
		}
		a.Versions = append(a.Versions, v)
		r.Artifact, r.Delivery, r.State = a.ID, r.ID, "delivered"
		addDelivery(w, Delivery{ID: r.ID, Title: a.Title, Kind: "result", Bot: r.Bot, Team: r.Team, Date: v.Date, Artifact: a.ID, Version: v.Number, Job: r.ID})
		if w.Deliveries[r.ID] == nil {
			return errors.New("inbox is full")
		}
		return nil
	})
}

func (s *Service) readJobOutcome(ctx context.Context, owner string, j Job) (Outcome, bool) {
	if s.opts.Read == nil {
		return Outcome{}, false
	}
	o, err := s.opts.Read(ctx, owner, j)
	if err != nil || o.State == "" {
		return Outcome{}, false
	}
	if (j.IsLocalOnly() || o.LocalOnly) && s.opts.LocalOnlyContract != nil {
		if err := s.opts.LocalOnlyContract(); err != nil {
			slog.Warn("hearth: local-only outcome awaits data contract", "job", j.ID, "err", err)
			return Outcome{}, false
		}
	}
	return o, true
}

func renderFile(title string, v Version, format string) ([]byte, string) {
	switch format {
	case "pdf":
		return pdf(title, v.Text), "application/pdf"
	case "csv":
		var out bytes.Buffer
		w := csv.NewWriter(&out)
		// Export real report sections as records, not model-provided CSV code.
		_ = w.Write([]string{"section", "text"})
		section := title
		for line := range strings.SplitSeq(v.Text, "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "#") {
				section = strings.TrimSpace(strings.TrimLeft(line, "#"))
			} else if line != "" {
				_ = w.Write([]string{csvCell(section), csvCell(line)})
			}
		}
		w.Flush()
		return out.Bytes(), "text/csv; charset=utf-8"
	default:
		return []byte(v.Text), "text/markdown; charset=utf-8"
	}
}
func csvCell(s string) string {
	if t := strings.TrimSpace(s); t != "" && strings.ContainsRune("=+-@", rune(t[0])) {
		return "'" + s
	}
	return s
}

// A small text-only PDF serializer. Escaped literal strings cannot inject PDF
// instructions. The Markdown download preserves all Unicode and formatting.
func pdf(title, body string) []byte {
	lines := []string{title, ""}
	for paragraph := range strings.SplitSeq(body, "\n") {
		r := []rune(paragraph)
		for len(r) > 88 {
			lines = append(lines, string(r[:88]))
			r = r[88:]
		}
		lines = append(lines, string(r))
	}
	var kids strings.Builder
	objs := []string{"<< /Type /Catalog /Pages 2 0 R >>", "", "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>"}
	for i := 0; i < len(lines); i += 48 {
		var text strings.Builder
		text.WriteString("BT /F1 10 Tf 48 747 Td 14 TL\n")
		for _, line := range lines[i:min(i+48, len(lines))] {
			text.WriteByte('(')
			for _, r := range line {
				if r == '(' || r == ')' || r == '\\' {
					text.WriteByte('\\')
				}
				if r < 32 || r > 126 {
					r = '?'
				}
				text.WriteRune(r)
			}
			text.WriteString(") Tj T*\n")
		}
		text.WriteString("ET\n")
		fmt.Fprintf(&kids, " %d 0 R", len(objs)+1)
		objs = append(objs, fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>", len(objs)+2), fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", text.Len(), text.String()))
	}
	objs[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s ] /Count %d >>", kids.String(), (len(objs)-3)/2)
	var out bytes.Buffer
	out.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objs))
	for i, o := range objs {
		offsets[i] = out.Len()
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	start := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, start)
	return out.Bytes()
}
