package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/lifecycle"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

var chatRequestID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,79}$`)

func (s *Server) handleChatTurns(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	authn, err := s.authenticateRequest(r)
	if err != nil || !authenticatedUploadClaims(authn.Claims) {
		s.jsonErr(w, http.StatusUnauthorized, "sign in to resume chat")
		return
	}
	if err := s.checkCookieCSRF(r, authn); err != nil {
		s.jsonErr(w, http.StatusForbidden, err.Error())
		return
	}
	owner := authn.Claims.UserID
	id := strings.TrimPrefix(r.URL.Path, "/v1/chat-turns")
	if id != "" {
		if !strings.HasPrefix(id, "/") || !chatRequestID.MatchString(id[1:]) {
			s.jsonErr(w, http.StatusNotFound, "turn not found")
			return
		}
		id = id[1:]
		turn := s.chatTurns.get(owner, id)
		if turn == nil {
			s.jsonErr(w, http.StatusNotFound, "turn not found")
			return
		}
		if !s.chatTurnVisible(r.Context(), authn.Claims, turn.Bot, w) {
			return
		}
		switch r.Method {
		case http.MethodGet:
			respondJSON(w, http.StatusOK, turn)
		case http.MethodDelete:
			respondJSON(w, http.StatusOK, s.chatTurns.stop(owner, id))
		default:
			s.jsonErr(w, http.StatusMethodNotAllowed, "GET or DELETE required")
		}
		return
	}
	if r.Method == http.MethodGet {
		bot, session := r.URL.Query().Get("bot"), r.URL.Query().Get("session_id")
		if !s.chatTurnVisible(r.Context(), authn.Claims, bot, w) {
			return
		}
		respondJSON(w, http.StatusOK, map[string]any{"turn": s.chatTurns.latest(owner, bot, session)})
		return
	}
	if r.Method != http.MethodPost {
		s.jsonErr(w, http.StatusMethodNotAllowed, "GET or POST required")
		return
	}
	s.createRetainedChatTurn(w, r, authn)
}

func (s *Server) createRetainedChatTurn(w http.ResponseWriter, r *http.Request, authn requestAuth) {
	owner := authn.Claims.UserID
	var request chatTurnRequest
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, restMessageBodyLimit)).Decode(&request) != nil || !chatRequestID.MatchString(request.ID) || (strings.TrimSpace(request.Message) == "" && len(request.UploadIDs) == 0) || len(request.Message) > chatTurnMaxBytes/2 || len(request.UploadIDs) > restMessageMaxUploads {
		s.jsonErr(w, http.StatusBadRequest, "request id and a bounded message are required")
		return
	}
	if request.Bot == "" {
		if request.SessionID == "" {
			request.SessionID = "console"
		}
		if err := validateSessionID(request.SessionID); err != nil {
			s.jsonErr(w, http.StatusBadRequest, err.Error())
			return
		}
	} else if request.SessionID != "" {
		s.jsonErr(w, http.StatusBadRequest, "bot conversations do not take a session id")
		return
	}
	if !s.chatTurnVisible(r.Context(), authn.Claims, request.Bot, w) {
		return
	}
	if s.runner == nil && s.cfg.RemoteConsole == nil {
		s.jsonErr(w, http.StatusServiceUnavailable, "chat unavailable")
		return
	}
	// Replays can outlive temporary uploads. Recover admitted work before pinning
	// files again; never execute another copy after an upload expires.
	if existing := s.chatTurns.get(owner, request.ID); existing != nil {
		if !sameChatRequest(existing.chatTurnRequest, request) {
			s.jsonErr(w, http.StatusConflict, "request id already used for a different message")
			return
		}
		respondJSON(w, http.StatusAccepted, existing)
		return
	}
	if len(request.UploadIDs) > 0 && s.cfg.RemoteConsole != nil {
		s.jsonErr(w, http.StatusServiceUnavailable, "uploads are unavailable on remote console gateways")
		return
	}
	job, ok := s.retainedChatJob(w, owner, request)
	if !ok {
		return
	}
	report, ok := s.retainedChatReport(w, owner, request)
	if !ok {
		return
	}
	attachments, releaseUploads, err := s.uploads.acquire(owner, request.UploadIDs, time.Now())
	if err != nil {
		s.jsonErr(w, http.StatusNotFound, errUploadUnavailable.Error())
		return
	}
	files := retainedChatFiles(attachments)
	ctx, timeout := context.WithTimeout(s.chatTurns.ctx, chatTurnTimeout)
	expiry := authn.Claims.ExpiresAt
	if authn.LoginID != "" {
		if login := s.logins.get(authn.LoginID); login != nil {
			expiry = login.ExpiresAt
		} else {
			expiry = time.Now()
		}
	}
	if !expiry.IsZero() {
		var deadline context.CancelFunc
		ctx, deadline = context.WithDeadline(ctx, expiry)
		old := timeout
		timeout = func() { deadline(); old() }
	}
	ctx, untrack := s.bindStream(ctx, authn.LoginID)
	stop := func() { untrack(); timeout() }
	turn, created, err := s.chatTurns.create(owner, request, stop, files...)
	if err != nil {
		stop()
		releaseUploads()
		s.jsonErr(w, http.StatusConflict, err.Error())
		return
	}
	if !created {
		stop()
		releaseUploads()
	} else {
		go s.executeChatTurn(ctx, authn.Claims, request, report, job, attachments, releaseUploads, stop)
	}
	respondJSON(w, http.StatusAccepted, turn)
}

func (s *Server) retainedChatReport(w http.ResponseWriter, owner string, request chatTurnRequest) (string, bool) {
	if request.Report == nil {
		return "", true
	}
	if request.Bot == "" || !chatRequestID.MatchString(request.Report.ID) || request.Report.Version < 1 {
		s.jsonErr(w, http.StatusBadRequest, "select a saved report version in a hob conversation")
		return "", false
	}
	if s.cfg.Hearth == nil || s.cfg.RemoteConsole != nil {
		s.jsonErr(w, http.StatusServiceUnavailable, "report context is unavailable on this gateway")
		return "", false
	}
	report, err := s.cfg.Hearth.ChatReport(canonicalUserPrincipal(owner), request.Bot, *request.Report)
	if err != nil {
		s.jsonErr(w, http.StatusNotFound, "report version unavailable in this conversation")
		return "", false
	}
	return report, true
}

// retainedChatJob returns a job's context when the job belongs to the signed-in owner and this hob.
func (s *Server) retainedChatJob(w http.ResponseWriter, owner string, request chatTurnRequest) (botChatJob, bool) {
	if request.Job == "" {
		return botChatJob{}, true
	}
	if request.Bot == "" || request.Report != nil {
		s.jsonErr(w, http.StatusBadRequest, "reply to a job in its hob's conversation")
		return botChatJob{}, false
	}
	if s.cfg.Hearth == nil || s.cfg.RemoteConsole != nil {
		s.jsonErr(w, http.StatusServiceUnavailable, "job context is unavailable on this gateway")
		return botChatJob{}, false
	}
	context, err := s.cfg.Hearth.ChatJob(canonicalUserPrincipal(owner), request.Bot, request.Job)
	if err != nil {
		s.jsonErr(w, http.StatusNotFound, "job unavailable in this conversation")
		return botChatJob{}, false
	}
	return botChatJob{ID: request.Job, Request: request.ID, Context: context}, true
}

func (s *Server) chatTurnVisible(ctx context.Context, claims *types.Claims, bot string, w http.ResponseWriter) bool {
	if bot == "" {
		return true
	}
	if s.cfg.RemoteConsole != nil {
		probe, cancel := context.WithTimeout(ctx, consoleProbeTimeout)
		defer cancel()
		_, err := s.cfg.RemoteConsole.QueryConsole(probe, &pb.QueryConsoleRequest{Identity: consoleIdentity(claims), Query: &pb.QueryConsoleRequest_Bot{Bot: &pb.ConsoleTarget{Id: bot}}})
		if err != nil {
			consoleHTTPError(s, w, err)
			return false
		}
		return true
	}
	if _, err := s.consoleOperations().Bot(ctx, claims, bot); err != nil {
		consoleHTTPError(s, w, consoleRPCError(err))
		return false
	}
	return true
}

func (s *Server) executeChatTurn(ctx context.Context, claims *types.Claims, request chatTurnRequest, report string, job botChatJob, attachments []types.Attachment, releaseUploads func(), stop context.CancelFunc) {
	defer s.chatTurns.wg.Done()
	defer stop()
	defer releaseUploads()
	if strings.TrimSpace(request.Message) == "" {
		request.Message = "Please examine the attached files."
	}
	emit := func(event string, payload proto.Message) {
		if ctx.Err() != nil {
			return
		}
		if task, ok := payload.(taskEvidenceEvent); ok {
			payload = task.ConsoleBotReply
		}
		raw, err := marshalRetainedChatPayload(payload, len(request.Message))
		if err == nil {
			err = s.chatTurns.event(claims.UserID, request.ID, event, raw)
		}
		if err != nil {
			_ = s.chatTurns.event(claims.UserID, request.ID, "error", chatErrorData("Cannot retain the reply. Inspect the recorded conversation before sending again."))
			stop()
		}
	}
	// A panic fails this turn like any other error: the journal below records it.
	err := lifecycle.Recover(s.log, func() (err error) {
		switch {
		case s.cfg.RemoteConsole != nil:
			var stream pb.ConsoleService_ChatConsoleClient
			stream, err = s.cfg.RemoteConsole.ChatConsole(ctx, &pb.ChatConsoleRequest{Identity: consoleIdentity(claims), Bot: request.Bot, Message: request.Message, SessionId: request.SessionID, TurnId: request.ID})
			if err == nil {
				for {
					var event *pb.ChatConsoleResponse
					event, err = stream.Recv()
					if errors.Is(err, io.EOF) {
						err = nil
						break
					}
					if err != nil {
						break
					}
					message := event.ProtoReflect()
					field := message.WhichOneof(message.Descriptor().Oneofs().ByName("event"))
					if field != nil {
						emit(string(field.Name()), message.Get(field).Message().Interface())
					}
				}
			}
		case request.Bot != "":
			err = s.runBotChat(ctx, claims, request.Bot, request.Message, report, job, attachments, func() (chatEmitter, error) { return emit, nil })
		default:
			var result messageResponse
			result, err = s.runConsoleChat(ctx, claims, messageRequest{Message: request.Message, SessionID: request.SessionID, TurnID: request.ID}, attachments, func() chatResponder { return &retainedResponder{emit: emit} })
			if err == nil {
				emit("final", protoMessageResponse(result))
			}
		}
		return err
	})
	if errors.Is(err, errChatFolded) {
		emit("accepted", &pb.ConsoleFailure{Message: err.Error()})
		return
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	turn := s.chatTurns.get(claims.UserID, request.ID)
	if turn != nil && activeChatTurn(turn.State) {
		message := "The reply ended without a result. Review the conversation before sending again."
		if err != nil {
			message = "The reply was interrupted: " + err.Error()
		}
		if saveErr := s.chatTurns.event(claims.UserID, request.ID, "error", chatErrorData(message)); saveErr != nil {
			s.log.Error("chat journal final write failed", "err", saveErr)
		}
	}
}

// A reply at the retention limit takes precedence over its optional gauge.
func marshalRetainedChatPayload(payload proto.Message, messageBytes int) ([]byte, error) {
	raw, err := protojson.Marshal(payload)
	if err != nil || len(raw)+messageBytes <= chatTurnPayloadLimit {
		return raw, err
	}
	reply := payload.ProtoReflect()
	field := reply.Descriptor().Fields().ByName("context_usage")
	if field == nil || !reply.Has(field) {
		return raw, nil
	}
	copy := proto.Clone(payload)
	copy.ProtoReflect().Clear(field)
	return protojson.Marshal(copy)
}

type retainedResponder struct{ emit chatEmitter }

func (*retainedResponder) Streaming() bool { return true }

func (r *retainedResponder) Typing(context.Context) error {
	r.emit("typing", &pb.ConsoleProgress{})
	return nil
}
func (r *retainedResponder) Interim(_ context.Context, text string) error {
	r.emit("interim", &pb.ConsoleProgress{Text: text})
	return nil
}
func (r *retainedResponder) Final(context.Context, string) error { return nil }
func (r *retainedResponder) Close()                              {}
func (r *retainedResponder) Prompt(_ context.Context, c Confirmation) error {
	return r.event("needs_confirmation", consoleConfirmation(c))
}
func (r *retainedResponder) event(name string, payload any) error {
	if message, ok := payload.(proto.Message); ok {
		r.emit(name, message)
		return nil
	}
	return errors.New("unsupported retained chat event")
}
