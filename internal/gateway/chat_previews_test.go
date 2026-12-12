package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/jpeg"
	"net/http"
	"path/filepath"
	"testing"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

type uploadTranscript struct{ turnID string }

func (s *uploadTranscript) ListFiltered(context.Context, string, string) ([]*pb.SessionRecord, error) {
	return []*pb.SessionRecord{{Id: "bot:chief", Channel: "bot", ChannelId: "chief", UserId: "alice"}}, nil
}

func (s *uploadTranscript) LoadMessages(context.Context, string) ([]*pb.SessionMessage, error) {
	return []*pb.SessionMessage{{Seq: 1, Role: "user", TurnId: s.turnID, Content: "prompt with attachment context"}}, nil
}

func TestChatPreviewSurvivesJournalRestartAndStaysWithOwner(t *testing.T) {
	loginPath := filepath.Join(t.TempDir(), "sessions.json")
	transcript := &uploadTranscript{}
	config := func(c *RESTConfig) {
		c.LoginSessionFile = loginPath
		c.IncomingDir = t.TempDir()
		c.Bots = stubBots{rec: &pb.BotRecord{Id: "chief", Owner: "user:alice", Enabled: true}}
		c.Transcripts = transcript
	}
	s := startWebREST(t, &captureRunner{}, config)
	imageBytes := new(bytes.Buffer)
	if err := jpeg.Encode(imageBytes, image.NewRGBA(image.Rect(0, 0, 320, 160)), nil); err != nil {
		t.Fatal(err)
	}
	auth := http.Header{"Authorization": {"Bearer " + mintJWTWith(t, "alice@idp", nil)}}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, webBaseURL(s)+"/v1/uploads", imageBytes)
	if err != nil {
		t.Fatal(err)
	}
	req.Header = auth.Clone()
	req.Header.Set("Content-Type", "image/jpeg")
	req.Header.Set("X-Upload-Name", "sketch.jpg")
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var upload uploadResponse
	if err := json.NewDecoder(response.Body).Decode(&upload); err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusCreated || upload.UploadID == "" {
		t.Fatalf("upload failed: %d", response.StatusCode)
	}
	response = doJSON(t, http.MethodPost, webBaseURL(s)+"/v1/chat-turns", `{"id":"with-preview","bot":"chief","message":"Describe the sketch","upload_ids":["`+upload.UploadID+`"]}`, auth)
	if turn := readChatTurn(t, response); len(turn.Files) != 1 || len(turn.Files[0].PreviewJPEG) == 0 {
		t.Fatal("missing preview on accepted turn")
	}
	completed := awaitChatTurn(t, s, "with-preview", "completed", auth)
	s.chatTurns.wg.Wait()
	// The protobuf JSON name uses camelCase, unlike its Go JSON struct tag.
	var envelope struct {
		TurnID string `json:"turnId"`
	}
	if err := json.Unmarshal(completed.Data, &envelope); err != nil || envelope.TurnID == "" {
		t.Fatalf("completed turn has no durable ID: %v", err)
	}
	transcript.turnID = envelope.TurnID
	response = doJSON(t, http.MethodDelete, webBaseURL(s)+"/v1/uploads/"+upload.UploadID, "", auth)
	_ = response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("could not discard original: %d", response.StatusCode)
	}

	restarted := startWebREST(t, &captureRunner{}, config)
	path := webBaseURL(restarted) + "/v1/sessions/bot:chief?chat=1"
	response = doJSON(t, http.MethodGet, path, "", auth)
	var view struct {
		Messages []struct {
			Content string
			Files   []chatFile
		}
	}
	err = json.NewDecoder(response.Body).Decode(&view)
	_ = response.Body.Close()
	if err != nil || response.StatusCode != http.StatusOK || len(view.Messages) != 1 {
		t.Fatalf("chat transcript unavailable: %d, %v", response.StatusCode, err)
	}
	msg := view.Messages[0]
	if msg.Content != "Describe the sketch" || len(msg.Files) != 1 || msg.Files[0].Name != "sketch.jpg" {
		t.Fatalf("lost the original message or file label: %q, %d files", msg.Content, len(msg.Files))
	}
	thumbnail, err := jpeg.DecodeConfig(bytes.NewReader(msg.Files[0].PreviewJPEG))
	if err != nil || thumbnail.Width != 128 || thumbnail.Height != 64 {
		t.Fatalf("invalid thumbnail after restart: %+v, %v", thumbnail, err)
	}
	if got := restarted.chatTurns.transcriptMetadata("bob", "chief"); len(got) != 0 {
		t.Fatal("another account matched the preview")
	}
}
