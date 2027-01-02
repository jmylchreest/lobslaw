package hearth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"mime"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

// PostDelivery accepts one bounded delivery per named agent turn. The caller
// derives owner, actor, turn ID, and the local-only restriction from the
// trusted execution identity. localOnly stamps Version.LocalOnly so the gate
// refuses chat and reports for versions that must stay local.
func (s *Service) PostDelivery(ctx context.Context, owner, bot, team, turnID, task, title, text, filename, encoded string, localOnly bool) (string, error) {
	return s.postDelivery(ctx, owner, bot, team, turnID, task, title, text, filename, encoded, "update", localOnly)
}

func deliveryID(bot, turnID string) string {
	sum := sha256.Sum256([]byte(bot + "\x00" + turnID))
	return "note-" + hex.EncodeToString(sum[:16])
}

// HasDelivery checks the durable delivery identity before projecting task results that may since have been pruned.
func (s *Service) HasDelivery(ctx context.Context, owner, bot, turnID string) (bool, error) {
	if err := s.ready(ctx); err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.state[owner]
	if w == nil {
		return false, nil
	}
	id := deliveryID(bot, turnID)
	return w.Deliveries[id] != nil || w.Artifacts[id] != nil, nil
}

func (s *Service) PostReminder(ctx context.Context, owner, bot, team, id, text string, localOnly bool) (string, error) {
	return s.postDelivery(ctx, owner, bot, team, "reminder-"+id, "", "Reminder", text, "", "", "reminder", localOnly)
}

func (s *Service) postDelivery(ctx context.Context, owner, bot, team, turnID, task, title, text, filename, encoded, kind string, localOnly bool) (string, error) {
	if err := s.ready(ctx); err != nil {
		return "", err
	}
	if turnID == "" || len(text) > 12000 || strings.TrimSpace(text) == "" && encoded == "" {
		return "", errors.New("supply a note or an attachment")
	}
	if err := s.validateJob(ctx, owner, JobInput{Title: title, Outcome: "Post a delivery", Bot: bot, Team: team, LocalOnly: localOnly}); err != nil {
		return "", err
	}
	id := deliveryID(bot, turnID)
	var file File
	var data []byte
	if encoded != "" {
		if len(encoded) > 90<<10 || len(filename) > 120 || filename == "" || filepath.Base(filename) != filename || strings.ContainsAny(filename, "\\/\r\n\x00") {
			return "", errors.New("use a plain filename and a file under 64 KB")
		}
		var err error
		data, err = base64.StdEncoding.DecodeString(encoded)
		if err != nil || len(data) > 64<<10 || len(data) == 0 {
			return "", errors.New("invalid or oversized attachment")
		}
		format := strings.ToLower(strings.TrimPrefix(filepath.Ext(filename), "."))
		switch format {
		case "pdf":
			if !strings.HasPrefix(string(data), "%PDF-") {
				return "", errors.New("invalid PDF header")
			}
		case "csv", "md", "txt":
			if !utf8.Valid(data) {
				return "", errors.New("the attachment must be UTF-8")
			}
		default:
			return "", errors.New("attachments must be PDF, CSV, Markdown, or text")
		}
		file = File{Name: filename, Format: format, Size: len(data), Blob: id}
	}
	return id, s.edit(owner, func(w *workspace) error {
		if w.Deliveries[id] != nil || w.Artifacts[id] != nil {
			return errNoChange
		}
		now := time.Now().UTC()
		d := Delivery{ID: id, Title: title, Text: text, Bot: bot, Team: team, Kind: kind, Date: now, Turn: turnID, Task: task, LocalOnly: localOnly}
		if file.Blob != "" {
			if w.Blobs == nil {
				w.Blobs = map[string][]byte{}
			}
			w.Blobs[id] = data
			w.Artifacts[id] = &Artifact{ID: id, Title: title, Bot: bot, Team: team, Versions: []Version{{Number: 1, Text: text, Date: now, Files: []File{file}, LocalOnly: localOnly}}}
			d.Artifact = id
			d.Version = 1
		}
		addDelivery(w, d)
		if w.Deliveries[id] == nil {
			return errors.New("inbox is full")
		}
		return nil
	})
}

func attachmentType(f File) string {
	if f.Format == "pdf" {
		return "application/pdf"
	}
	if f.Format == "csv" {
		return "text/csv; charset=utf-8"
	}
	if f.Format == "md" {
		return "text/markdown; charset=utf-8"
	}
	if typ := mime.TypeByExtension("." + f.Format); typ != "" {
		return typ
	}
	return "application/octet-stream"
}
