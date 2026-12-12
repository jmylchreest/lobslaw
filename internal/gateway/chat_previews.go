package gateway

import (
	"bytes"
	"encoding/json"
	"image"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"os"
	"slices"
	"time"

	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

const (
	chatPreviewEdge    = 128
	chatPreviewPixels  = 8 << 20
	chatPreviewMaxJPEG = 6 << 10
	chatPreviewCount   = 4
	// Encrypted journal records reserve separate space for base64 previews.
	chatPreviewRecordBytes = chatPreviewMaxJPEG * chatPreviewCount * 4 / 3
)

func retainedChatFiles(attachments []types.Attachment) []chatFile {
	files := make([]chatFile, 0, len(attachments))
	var previews int
	for _, attachment := range attachments {
		file := chatFile{Name: attachment.Filename, MIME: attachment.MimeType, Size: attachment.Size}
		if attachment.Kind == types.AttachmentImage && previews < chatPreviewCount {
			previews++
			file.PreviewJPEG = chatThumbnail(attachment.LocalPath)
		}
		files = append(files, file)
	}
	return files
}

// Decode only bounded raster images and re-encode a thumbnail without
// the upload's embedded metadata. The original keeps its staging lifetime.
func chatThumbnail(path string) []byte {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > chatPreviewPixels/cfg.Height {
		return nil
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil
	}
	img, _, err := image.Decode(f)
	if err != nil {
		return nil
	}
	b := img.Bounds()
	width, height := b.Dx(), b.Dy()
	if width <= 0 || height <= 0 || width > chatPreviewPixels/height {
		return nil
	}
	div := max(width, height, chatPreviewEdge)
	w, h := max(1, width*chatPreviewEdge/div), max(1, height*chatPreviewEdge/div)
	thumb := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			thumb.Set(x, y, img.At(b.Min.X+x*width/w, b.Min.Y+y*height/h))
		}
	}
	for _, quality := range []int{72, 45} {
		var buf bytes.Buffer
		if jpeg.Encode(&buf, thumb, &jpeg.Options{Quality: quality}) == nil && buf.Len() <= chatPreviewMaxJPEG {
			return buf.Bytes()
		}
	}
	return nil
}

type transcriptExtras struct {
	Clarification *turn.Clarification
	Text          string
	Files         []chatFile
}

// Match journal records to durable transcript messages by the server's
// reply turn ID, and never by user-supplied text or a temporary file path.
func (t *chatTurns) transcriptMetadata(owner, bot string) map[string]transcriptExtras {
	t.mu.Lock()
	defer t.mu.Unlock()
	extras := make(map[string]transcriptExtras)
	now := time.Now()
	for _, turn := range t.entries {
		if turn.Owner != owner || turn.Bot != bot || turn.Event != "reply" || now.Sub(turn.CreatedAt) >= chatTurnTTL {
			continue
		}
		if len(turn.Files) == 0 && (turn.Clarification == nil || turn.Clarification.Answer == nil) {
			continue
		}
		var reply struct {
			TurnID string `json:"turnId"`
		}
		if json.Unmarshal(turn.Data, &reply) == nil && reply.TurnID != "" {
			extras[reply.TurnID] = transcriptExtras{Clarification: turn.Clarification, Text: turn.Message, Files: slices.Clone(turn.Files)}
		}
	}
	return extras
}
