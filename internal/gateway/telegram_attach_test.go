package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type capturedUpload struct {
	method   string
	field    string
	filename string
	body     string
	chatID   string
}

// fakeBotAPI records what was uploaded, so the tests assert on the
// Bot API call rather than on our own intent.
func fakeBotAPI(t *testing.T, status int) (*httptest.Server, *[]capturedUpload) {
	t.Helper()
	var mu sync.Mutex
	var got []capturedUpload
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up := capturedUpload{method: r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]}
		_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err == nil {
			mr := multipart.NewReader(r.Body, params["boundary"])
			for {
				part, err := mr.NextPart()
				if err != nil {
					break
				}
				b, _ := io.ReadAll(part)
				switch part.FormName() {
				case "chat_id":
					up.chatID = string(b)
				default:
					up.field = part.FormName()
					up.filename = part.FileName()
					up.body = string(b)
				}
			}
		}
		mu.Lock()
		got = append(got, up)
		mu.Unlock()
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(srv.Close)
	return srv, &got
}

func attachHandler(t *testing.T, srvURL string) *TelegramHandler {
	t.Helper()
	h, err := NewTelegramHandler(TelegramConfig{BotToken: "t", Mode: TelegramModePoll, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}, newAgentFor(t))
	if err != nil {
		t.Fatal(err)
	}
	h.base = srvURL
	return h
}

func openerFor(body string) ArtifactOpener {
	return func(string) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader(body)), nil
	}
}

// The point of the whole change: audio a turn generated has to reach
// the user as bytes, not as a sentence describing a path.
func TestSendAttachmentsUploadsTheFile(t *testing.T) {
	t.Parallel()
	srv, got := fakeBotAPI(t, http.StatusOK)
	h := attachHandler(t, srv.URL)

	h.SendAttachments(t.Context(), 42, []types.Attachment{{
		Kind: types.AttachmentVoice, MimeType: "audio/ogg",
		Reference: "store:generated/hello.ogg", Filename: "hello.ogg",
	}}, openerFor("OGGDATA"))

	if len(*got) != 1 {
		t.Fatalf("uploads = %d, want 1", len(*got))
	}
	up := (*got)[0]
	if up.method != "sendVoice" || up.field != "voice" {
		t.Errorf("method/field = %s/%s, want sendVoice/voice", up.method, up.field)
	}
	if up.body != "OGGDATA" {
		t.Errorf("uploaded %q, want the artifact bytes", up.body)
	}
	if up.chatID != "42" {
		t.Errorf("chat_id = %q, want 42", up.chatID)
	}
	if up.filename != "hello.ogg" {
		t.Errorf("filename = %q", up.filename)
	}
}

// Voice goes to sendVoice whatever the container. Telegram renders an
// mp3 sent this way as a waveform, identically to an OGG; routing it
// to sendAudio instead produces a file row with a filename, which is
// the wrong thing for someone who asked to hear something.
// TestLiveTelegramAcceptsMP3AsVoice is the check against the real API.
func TestVoiceAlwaysUsesSendVoice(t *testing.T) {
	t.Parallel()
	for _, mimeType := range []string{"audio/ogg", "audio/mpeg", "audio/wav"} {
		srv, got := fakeBotAPI(t, http.StatusOK)
		h := attachHandler(t, srv.URL)

		h.SendAttachments(t.Context(), 1, []types.Attachment{{
			Kind: types.AttachmentVoice, MimeType: mimeType,
			Reference: "store:a", Filename: "a",
		}}, openerFor("AUDIO"))

		if len(*got) != 1 || (*got)[0].method != "sendVoice" {
			t.Errorf("%s → %+v, want a single sendVoice", mimeType, *got)
		}
	}
}

func TestAttachmentKindPicksTheMethod(t *testing.T) {
	t.Parallel()
	for kind, want := range map[types.AttachmentKind]string{
		types.AttachmentImage:    "sendPhoto",
		types.AttachmentVideo:    "sendVideo",
		types.AttachmentDocument: "sendDocument",
		types.AttachmentAudio:    "sendAudio",
	} {
		srv, got := fakeBotAPI(t, http.StatusOK)
		h := attachHandler(t, srv.URL)
		h.SendAttachments(t.Context(), 1, []types.Attachment{{Kind: kind, Reference: "store:f"}}, openerFor("x"))
		if len(*got) != 1 || (*got)[0].method != want {
			t.Errorf("kind %s → %+v, want %s", kind, *got, want)
		}
	}
}

// One bad attachment must not take the others with it. The reply text
// has already been sent, so a failure here costs a file, not the answer.
func TestOneFailedAttachmentDoesNotBlockTheRest(t *testing.T) {
	t.Parallel()
	srv, got := fakeBotAPI(t, http.StatusOK)
	h := attachHandler(t, srv.URL)

	var calls int
	open := func(ref string) (io.ReadCloser, error) {
		calls++
		if strings.Contains(ref, "missing") {
			return nil, errors.New("no such file")
		}
		return io.NopCloser(strings.NewReader("DATA")), nil
	}
	h.SendAttachments(t.Context(), 1, []types.Attachment{
		{Kind: types.AttachmentAudio, Reference: "store:missing.mp3"},
		{Kind: types.AttachmentAudio, Reference: "store:present.mp3"},
	}, open)

	if calls != 2 {
		t.Errorf("opener called %d times, want 2 — the second attachment was skipped", calls)
	}
	if len(*got) != 1 {
		t.Errorf("uploads = %d, want 1 (the readable one)", len(*got))
	}
}

// With no opener the files cannot be delivered. Saying so beats
// pretending the turn succeeded in full.
func TestNoOpenerIsReportedNotSilent(t *testing.T) {
	t.Parallel()
	var buf strings.Builder
	h, err := NewTelegramHandler(TelegramConfig{
		BotToken: "t",
		Mode:     TelegramModePoll,
		Logger:   slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn})),
	}, newAgentFor(t))
	if err != nil {
		t.Fatal(err)
	}
	h.SendAttachments(t.Context(), 1, []types.Attachment{{Kind: types.AttachmentAudio, Reference: "store:a"}}, nil)
	if !strings.Contains(buf.String(), "no artifact opener") {
		t.Errorf("dropped attachments without warning; log was: %s", buf.String())
	}
}

type telegramArtifactReader struct {
	remaining int64
	read      int64
	closed    bool
}

func (r *telegramArtifactReader) Read(p []byte) (int, error) {
	if r.remaining == 0 {
		return 0, io.EOF
	}
	n := int(min(int64(len(p)), r.remaining))
	clear(p[:n])
	r.remaining -= int64(n)
	r.read += int64(n)
	return n, nil
}

func (r *telegramArtifactReader) Close() error {
	r.closed = true
	return nil
}

type telegramAttachmentTransport func(*http.Request) (*http.Response, error)

func (f telegramAttachmentTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestTelegramAttachmentByteCeiling(t *testing.T) {
	for _, size := range []int64{telegramArtifactMaxBytes - 1, telegramArtifactMaxBytes, telegramArtifactMaxBytes + 1, telegramArtifactMaxBytes * 10} {
		t.Run(strconv.FormatInt(size, 10), func(t *testing.T) {
			h := attachHandler(t, "https://telegram.invalid")
			reader := &telegramArtifactReader{remaining: size}
			var uploads, refusals int
			h.client.Transport = telegramAttachmentTransport(func(req *http.Request) (*http.Response, error) {
				defer func() { _ = req.Body.Close() }()
				switch {
				case strings.HasSuffix(req.URL.Path, "/sendMessage"):
					var message struct {
						ChatID int64  `json:"chat_id"`
						Text   string `json:"text"`
					}
					if err := json.NewDecoder(req.Body).Decode(&message); err != nil {
						t.Fatal(err)
					}
					if message.ChatID != 42 || !strings.Contains(message.Text, "large.bin") || !strings.Contains(message.Text, "50 MB upload limit") {
						t.Fatalf("unclear refusal: %+v", message)
					}
					refusals++
				case strings.HasSuffix(req.URL.Path, "/sendDocument"):
					_, params, err := mime.ParseMediaType(req.Header.Get("Content-Type"))
					if err != nil {
						t.Fatal(err)
					}
					mr := multipart.NewReader(req.Body, params["boundary"])
					var fileBytes int64
					for {
						part, err := mr.NextPart()
						if errors.Is(err, io.EOF) {
							break
						}
						if err != nil {
							t.Fatal(err)
						}
						n, err := io.Copy(io.Discard, part)
						if err != nil {
							t.Fatal(err)
						}
						if part.FormName() == "document" {
							fileBytes = n
						}
					}
					want := size
					if uploads > 0 || size > telegramArtifactMaxBytes {
						want = 1
					}
					if fileBytes != want {
						t.Errorf("uploaded bytes = %d, want %d", fileBytes, want)
					}
					uploads++
				default:
					t.Fatalf("unexpected request: %s", req.URL.Path)
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"ok":true}`)), Header: make(http.Header)}, nil
			})
			open := func(ref string) (io.ReadCloser, error) {
				if ref == "store:large" {
					return reader, nil
				}
				return io.NopCloser(strings.NewReader("x")), nil
			}
			h.SendAttachments(t.Context(), 42, []types.Attachment{
				{Reference: "store:large", Filename: "large.bin", Size: 1},
				{Reference: "store:small", Filename: "small.bin"},
			}, open)
			wantUploads, wantRefusals := 2, 0
			if size > telegramArtifactMaxBytes {
				wantUploads, wantRefusals = 1, 1
			}
			if uploads != wantUploads || refusals != wantRefusals {
				t.Errorf("uploads/refusals = %d/%d, want %d/%d", uploads, refusals, wantUploads, wantRefusals)
			}
			if reader.read != min(size, telegramArtifactMaxBytes+1) || !reader.closed {
				t.Errorf("reader: read %d bytes, closed %t", reader.read, reader.closed)
			}
		})
	}
}

func TestTelegramAttachmentCancelledBeforeOpen(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	h := attachHandler(t, "https://telegram.invalid")
	err := h.sendAttachment(ctx, 42, types.Attachment{Reference: "store:file"}, func(string) (io.ReadCloser, error) {
		t.Fatal("opened artifact after cancellation")
		return nil, errors.New("unexpected open")
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want cancellation", err)
	}
}

func TestTelegramAttachmentInFlightCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		h := attachHandler(t, "https://telegram.invalid")
		stop := make(chan struct{})
		defer close(stop)
		h.client.Transport = telegramAttachmentTransport(func(req *http.Request) (*http.Response, error) {
			defer func() { _ = req.Body.Close() }()
			select {
			case <-req.Context().Done():
				return nil, req.Context().Err()
			case <-stop:
				return nil, errors.New("test ended before upload was cancelled")
			}
		})
		result := make(chan error, 1)
		go func() {
			result <- h.sendAttachment(ctx, 42, types.Attachment{Reference: "store:file"}, openerFor("DATA"))
		}()
		synctest.Wait()
		cancel()
		synctest.Wait()
		select {
		case err := <-result:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("error = %v, want cancellation", err)
			}
		default:
			t.Error("upload did not stop when the turn was cancelled")
		}
	})
}

type telegramAttachmentRunner struct {
	deadline time.Time
}

func (r *telegramAttachmentRunner) Run(ctx context.Context, _ turn.Request) (*turn.Response, error) {
	r.deadline, _ = ctx.Deadline()
	return &turn.Response{Reply: "File ready", Attachments: []types.Attachment{{Reference: "store:file"}}}, nil
}

func (r *telegramAttachmentRunner) Resume(ctx context.Context, req turn.Request, _ []turn.Message) (*turn.Response, error) {
	return r.Run(ctx, req)
}

func TestTelegramAttachmentUsesBoundedDeliveryDeadline(t *testing.T) {
	for _, resumed := range []bool{false, true} {
		t.Run(strconv.FormatBool(resumed), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
			defer cancel()
			h := attachHandler(t, "https://telegram.invalid")
			runner := &telegramAttachmentRunner{}
			h.runner = runner
			h.cfg.UnknownUserScope = "default"
			h.cfg.ArtifactOpener = openerFor("DATA")
			h.cfg.HardTimeout = time.Minute
			h.cfg.TypingInterval = -1
			h.cfg.InterimTimeout = -1
			h.client.Timeout = 0
			var uploads int
			h.client.Transport = telegramAttachmentTransport(func(req *http.Request) (*http.Response, error) {
				defer func() { _ = req.Body.Close() }()
				if strings.HasSuffix(req.URL.Path, "/sendDocument") {
					deadline, ok := req.Context().Deadline()
					if !ok || !deadline.Before(runner.deadline) || time.Until(deadline) <= 0 || time.Until(deadline) > telegramAPIRequestTimeout {
						t.Errorf("upload deadline = %v, want a live delivery bound before compute/lease deadline %v", deadline, runner.deadline)
					}
					uploads++
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"ok":true}`)), Header: make(http.Header)}, nil
			})
			if resumed {
				h.resumeAfterApproval(ctx, &Prompt{
					TurnID: "turn", ChannelID: "42", SessionID: "42", RaisedFor: "alice",
					Continuation: &Continuation{},
				})
			} else {
				h.handleMessage(ctx, &tgMessage{
					MessageID: 1, Chat: tgChat{ID: 42}, From: &tgUser{ID: 42}, Text: "make a file",
				})
			}
			if uploads != 1 {
				t.Errorf("uploads = %d, want 1", uploads)
			}
		})
	}
}

// foldRunner records every turn's message.
type foldRunner struct {
	mu       sync.Mutex
	messages []string
}

func (r *foldRunner) Run(_ context.Context, req turn.Request) (*turn.Response, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.messages = append(r.messages, req.Message)
	return &turn.Response{Reply: "ok"}, nil
}

func (r *foldRunner) Resume(ctx context.Context, req turn.Request, _ []turn.Message) (*turn.Response, error) {
	return r.Run(ctx, req)
}

// #455: a photo sent during a debounce window gets its own turn.
func TestTelegramMediaIsNotFoldedIntoACollectingTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := attachHandler(t, "https://telegram.invalid")
		runner := &foldRunner{}
		h.runner = runner
		h.gate = NewTurnGate(QueueDebounce, 500*time.Millisecond, nil)
		h.cfg.UnknownUserScope = "default"
		h.cfg.TypingInterval, h.cfg.InterimTimeout = -1, -1
		h.client.Transport = telegramAttachmentTransport(func(req *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"ok":true}`)), Header: make(http.Header)}, nil
		})
		ctx := t.Context()
		var wg sync.WaitGroup
		wg.Go(func() {
			h.handleMessage(ctx, &tgMessage{MessageID: 1, Chat: tgChat{ID: 42}, From: &tgUser{ID: 42}, Text: "what is in this picture?"})
		})
		// The text message is now waiting in its fold window; the photo arrives inside it.
		synctest.Wait()
		wg.Go(func() {
			h.handleMessage(ctx, &tgMessage{MessageID: 2, Chat: tgChat{ID: 42}, From: &tgUser{ID: 42}, Caption: "this one", Photo: []tgPhotoSize{{FileID: "photo-1", Width: 10, Height: 10}}})
		})
		wg.Wait()
		runner.mu.Lock()
		defer runner.mu.Unlock()
		if len(runner.messages) != 2 {
			t.Fatalf("turns run = %q; the photo was folded into the text turn and its image lost", runner.messages)
		}
	})
}
