package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type promptAttachmentRunner struct {
	resumes int
	compute context.Context
}

func (r *promptAttachmentRunner) Run(ctx context.Context, _ turn.Request) (*turn.Response, error) {
	r.compute = ctx
	return &turn.Response{
		NeedsConfirmation:  true,
		ConfirmationReason: "budget exceeded on spend",
		Messages:           []turn.Message{{Role: "user", Content: "generate an image"}},
		Attachments: []types.Attachment{{
			Kind: types.AttachmentImage, Filename: "generated.png", Reference: "store:generated.png",
		}},
	}, nil
}

func (r *promptAttachmentRunner) Resume(context.Context, turn.Request, []turn.Message) (*turn.Response, error) {
	r.resumes++
	return &turn.Response{Reply: "resumed reply"}, nil
}

// Route uploads to the existing fake servers while the prompt harness records messages.
func promptUploadClient(t *testing.T, target string, match func(string) bool, uploads *atomic.Int32) *http.Client {
	t.Helper()
	u, err := url.Parse(target)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Client{Transport: telegramAttachmentTransport(func(req *http.Request) (*http.Response, error) {
		if match(req.URL.Path) {
			uploads.Add(1)
			req = req.Clone(req.Context())
			req.URL.Scheme, req.URL.Host = u.Scheme, u.Host
		}
		return http.DefaultTransport.RoundTrip(req)
	})}
}

func TestTelegramPromptDeliversAttachmentBeforeApproval(t *testing.T) {
	t.Parallel()
	srv, uploaded := fakeBotAPI(t, http.StatusOK)
	var uploads atomic.Int32
	h := newTGPromptHarness(t, newAgentFor(t), TelegramConfig{
		UnknownUserScope: "public", ArtifactOpener: openerFor("PNGDATA"),
		TypingInterval: -1, InterimTimeout: -1,
		HTTPClient: promptUploadClient(t, srv.URL, func(path string) bool {
			return strings.HasSuffix(path, "/sendPhoto")
		}, &uploads),
	})
	runner := &promptAttachmentRunner{}
	h.handler.runner = runner
	message := `{"update_id":1,"message":{"message_id":1,"chat":{"id":42,"type":"private"},
		"from":{"id":1},"text":"generate an image"}}`
	if rec := postUpdate(t, h.handler, "test-webhook-secret", message); rec.Code != http.StatusOK {
		t.Fatalf("message webhook status = %d", rec.Code)
	}

	id := callbackDataFor(t, h.capturedCalls(), "approve")
	if id == "" || !anyContains(sendMessageTexts(t, h.capturedCalls()), "budget exceeded on spend") {
		t.Fatal("confirmation keyboard with the budget reason was not sent")
	}
	if got := uploads.Load(); got != 1 {
		t.Fatalf("uploads before approval = %d, want 1", got)
	}
	if len(*uploaded) != 1 || (*uploaded)[0].filename != "generated.png" || (*uploaded)[0].body != "PNGDATA" {
		t.Fatalf("uploaded files = %+v, want generated.png with its bytes", *uploaded)
	}

	// Approving resumes the original turn; its earlier attachment must not be sent again.
	update := `{"update_id":2,"callback_query":{"id":"cb-file","from":{"id":1},
		"message":{"message_id":2,"chat":{"id":42,"type":"private"}},
		"data":"prompt:approve:` + id + `"}}`
	if rec := postUpdate(t, h.handler, "test-webhook-secret", update); rec.Code != http.StatusOK {
		t.Fatalf("approval webhook status = %d", rec.Code)
	}
	if runner.resumes != 1 || !slices.Contains(sendMessageTexts(t, h.capturedCalls()), "resumed reply") {
		t.Fatal("approval did not deliver the resumed reply")
	}
	if got := uploads.Load(); got != 1 {
		t.Fatalf("uploads after approval = %d, want 1 overall", got)
	}
}

func TestSlackPromptDeliversAttachmentBeforeApproval(t *testing.T) {
	t.Parallel()
	f := newFakeSlackUpload(t)
	var uploads atomic.Int32
	h := newSlackHarness(t, newAgentFor(t), SlackConfig{
		AllowedChannels: []string{"*"}, UnknownUserScope: "public",
		Prompts: NewPromptRegistry(), ArtifactOpener: openerFor("PNGDATA"),
	})
	runner := &promptAttachmentRunner{}
	h.h.runner = runner
	h.h.api.client = promptUploadClient(t, f.srv.URL, func(path string) bool {
		return strings.HasPrefix(path, "/files.") || path == "/upload-slot"
	}, &uploads)
	h.h.handleEvent(t.Context(), dmEvent("generate an image"))

	var action string
	for _, call := range append(h.callsTo("chat.postMessage"), h.callsTo("chat.update")...) {
		blocks, _ := call.Body["blocks"].([]any)
		for _, block := range blocks {
			b, _ := block.(map[string]any)
			elements, _ := b["elements"].([]any)
			for _, element := range elements {
				button, _ := element.(map[string]any)
				id, _ := button["action_id"].(string)
				if strings.HasPrefix(id, "prompt:approve:") {
					action = id
				}
			}
		}
	}
	if action == "" || !anyContains(h.posted(), "budget exceeded on spend") {
		t.Fatal("confirmation blocks with the budget reason were not sent")
	}
	if got := uploads.Load(); got != 3 {
		t.Fatalf("upload requests before approval = %d, want one three-step upload", got)
	}
	if f.gotFilename != "generated.png" || string(f.gotBody) != "PNGDATA" || f.gotComplete["channel_id"] != "D0ALICE" {
		t.Fatalf("upload = %q, %q, %+v; want generated.png shared to D0ALICE", f.gotFilename, f.gotBody, f.gotComplete)
	}

	// The real button path resolves the prompt and delivers a reply without another upload.
	h.h.handleInteraction(t.Context(), slackInteraction{
		Type: "block_actions", User: slackActor{ID: "U0ALICE"}, Team: slackTeamRef{ID: "T0TEAM"},
		Channel: slackChanRef{ID: "D0ALICE"}, Message: slackMsgRef{TS: "1700000000.000001"},
		Actions: []slackAction{{ActionID: action}},
	})
	if runner.resumes != 1 || !slices.Contains(h.posted(), "resumed reply") {
		t.Fatal("approval did not deliver the resumed reply")
	}
	if got := uploads.Load(); got != 3 {
		t.Fatalf("upload requests after approval = %d, want one three-step upload overall", got)
	}
}

func TestTelegramSlowPromptDeliversAttachmentAfterComputeDeadline(t *testing.T) {
	t.Parallel()
	runner := &promptAttachmentRunner{}
	var uploads int
	var promptID string
	client := &http.Client{Transport: telegramAttachmentTransport(func(req *http.Request) (*http.Response, error) {
		if strings.HasSuffix(req.URL.Path, "/sendMessage") {
			var body struct {
				ReplyMarkup struct {
					InlineKeyboard [][]struct {
						Data string `json:"callback_data"`
					} `json:"inline_keyboard"`
				} `json:"reply_markup"`
			}
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if len(body.ReplyMarkup.InlineKeyboard) > 0 {
				promptID = strings.TrimPrefix(body.ReplyMarkup.InlineKeyboard[0][0].Data, "prompt:approve:")
				// Hold the Bot API's keyboard response until compute expires; the lease stays live.
				<-runner.compute.Done()
			}
		}
		if strings.HasSuffix(req.URL.Path, "/sendPhoto") {
			if err := req.Context().Err(); err != nil {
				t.Fatalf("upload context: %v", err)
			}
			if _, ok := req.Context().Deadline(); !ok {
				t.Fatal("upload has no delivery deadline")
			}
			if err := req.ParseMultipartForm(1 << 20); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = req.MultipartForm.RemoveAll() }()
			file, header, err := req.FormFile("photo")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = file.Close() }()
			body, err := io.ReadAll(file)
			if err != nil || header.Filename != "generated.png" || string(body) != "PNGDATA" {
				t.Fatalf("upload = %q, %q, %v", header.Filename, body, err)
			}
			uploads++
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(bytes.NewBufferString(`{"ok":true}`))}, nil
	})}
	h, err := NewTelegramHandler(TelegramConfig{
		BotToken: "token", WebhookSecret: "test-webhook-secret", UnknownUserScope: "public",
		Prompts: NewPromptRegistry(), ArtifactOpener: openerFor("PNGDATA"), HTTPClient: client,
		TypingInterval: -1, InterimTimeout: -1, HardTimeout: 50 * time.Millisecond,
	}, runner)
	if err != nil {
		t.Fatal(err)
	}
	message := `{"update_id":1,"message":{"message_id":1,"chat":{"id":42,"type":"private"},"from":{"id":1},"text":"generate an image"}}`
	if rec := postUpdate(t, h, "test-webhook-secret", message); rec.Code != http.StatusOK {
		t.Fatalf("webhook = %d", rec.Code)
	}
	if promptID == "" || runner.compute.Err() != context.DeadlineExceeded || uploads != 1 {
		t.Fatalf("prompt = %q, compute error = %v, uploads = %d; want one upload after deadline", promptID, runner.compute.Err(), uploads)
	}
	update := `{"update_id":2,"callback_query":{"id":"cb-file","from":{"id":1},"message":{"message_id":2,"chat":{"id":42,"type":"private"}},"data":"prompt:approve:` + promptID + `"}}`
	if rec := postUpdate(t, h, "test-webhook-secret", update); rec.Code != http.StatusOK {
		t.Fatalf("approval = %d", rec.Code)
	}
	if runner.resumes != 1 || uploads != 1 {
		t.Fatalf("resumes = %d, uploads = %d; want one each", runner.resumes, uploads)
	}
}
