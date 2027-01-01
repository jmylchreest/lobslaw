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

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/hearth"
	"github.com/jmylchreest/lobslaw/internal/lifecycle"
	"github.com/jmylchreest/lobslaw/internal/turn"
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
		if !strings.HasPrefix(id, "/") {
			s.jsonErr(w, http.StatusNotFound, "turn not found")
			return
		}
		// A trailing /resume claims the turn's checkpoint instead of reading it.
		id, resume := strings.CutSuffix(id[1:], "/resume")
		if !chatRequestID.MatchString(id) {
			s.jsonErr(w, http.StatusNotFound, "turn not found")
			return
		}
		turn := s.chatTurns.get(owner, id)
		if turn == nil {
			s.jsonErr(w, http.StatusNotFound, "turn not found")
			return
		}
		if !s.chatTurnVisible(r.Context(), authn.Claims, turn.Bot, w) {
			return
		}
		switch {
		case resume:
			if r.Method != http.MethodPost {
				s.jsonErr(w, http.StatusMethodNotAllowed, "POST required")
				return
			}
			s.resumeChatTurn(w, r, authn, id)
		case r.Method == http.MethodGet:
			respondJSON(w, http.StatusOK, turn)
		case r.Method == http.MethodDelete:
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
		found := s.chatTurns.discover(owner, bot, session)
		if bot != "" && session == "" && s.conversationCleared(r.Context(), SessionRef{Channel: botChannel, ChannelID: bot, UserID: owner}) {
			found = clearedDiscovery(found)
		}
		respondJSON(w, http.StatusOK, found)
		return
	}
	if r.Method != http.MethodPost {
		s.jsonErr(w, http.StatusMethodNotAllowed, "GET or POST required")
		return
	}
	s.createRetainedChatTurn(w, r, authn)
}

// chatTurnContext bounds a retained turn's execution: the journal's parent,
// the execution ceiling, the credential expiry deadline and stream tracking.
func (s *Server) chatTurnContext(authn requestAuth) (context.Context, context.CancelFunc) {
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
	return ctx, func() { untrack(); timeout() }
}

// chatResumeFailed is the fixed client text when a claimed checkpoint cannot start a resumed run.
const chatResumeFailed = "This reply could not be resumed. Review the conversation and send a new message."

// localCheckpoints reports whether this node runs turns itself, so a checkpoint saved here can
// be resumed here. A remote console or a remote runner continues elsewhere.
func (s *Server) localCheckpoints() bool {
	remote, ok := s.runner.(interface{ RunsElsewhere() bool })
	return s.cfg.RemoteConsole == nil && (!ok || !remote.RunsElsewhere())
}

// resumeChatTurn claims an interrupted turn's checkpoint for a resumed reply.
func (s *Server) resumeChatTurn(w http.ResponseWriter, r *http.Request, authn requestAuth, id string) {
	owner := authn.Claims.UserID
	saved := s.chatTurns.get(owner, id)
	if saved == nil {
		s.jsonErr(w, http.StatusNotFound, "chat turn not found")
		return
	}
	if !s.localCheckpoints() {
		s.jsonErr(w, http.StatusConflict, "This node cannot resume replies. Review the conversation and send a new message.")
		return
	}
	// Re-resolve the saved request's context before claiming: a refusal must
	// leave the interrupted turn untouched with its checkpoint intact.
	job, ok := s.retainedChatJob(w, owner, saved.chatTurnRequest)
	if !ok {
		return
	}
	report, ok := s.retainedChatReport(w, owner, saved.chatTurnRequest)
	if !ok {
		return
	}
	// The resumed run reads the files the checkpoint transcript points at, so
	// they must still exist: a restart sweeps unpinned uploads.
	attachments, releaseUploads, err := s.uploads.acquire(owner, saved.UploadIDs, time.Now())
	if err != nil {
		s.jsonErr(w, http.StatusConflict, "The attached files are no longer available. Send the message again.")
		return
	}
	ctx, stop := s.chatTurnContext(authn)
	claimed, checkpoint, err := s.chatTurns.claimResume(owner, id, stop)
	if err != nil {
		stop()
		releaseUploads()
		switch {
		case errors.Is(err, errChatNotInterrupted):
			s.jsonErr(w, http.StatusConflict, "This reply is not interrupted.")
		case errors.Is(err, errChatNoCheckpoint):
			s.jsonErr(w, http.StatusConflict, "This reply has no checkpoint to resume from.")
		case errors.Is(err, errChatResumeExpired):
			s.jsonErr(w, http.StatusConflict, "This reply is too old to resume. Review the conversation and send a new message.")
		case errors.Is(err, errChatUncertainCheckpoint):
			s.jsonErr(w, http.StatusConflict, "An action may have run after the last checkpoint. Review the conversation and send a new message.")
		case errors.Is(err, errChatConversationBusy), errors.Is(err, errChatCapacity):
			s.jsonErr(w, http.StatusTooManyRequests, err.Error())
		default:
			s.log.Error("chat checkpoint claim failed", "turn", id, "err", err)
			s.jsonErr(w, http.StatusInternalServerError, chatResumeFailed)
		}
		return
	}
	var savedCheckpoint pb.Continuation
	if err := proto.Unmarshal(checkpoint, &savedCheckpoint); err != nil {
		s.failResume(w, owner, id, stop, releaseUploads, err)
		return
	}
	continuation, err := turn.DecodeContinuation(&savedCheckpoint, s.cfg.DefaultBudget.Caps())
	if err != nil {
		s.failResume(w, owner, id, stop, releaseUploads, err)
		return
	}
	ctx = context.WithValue(ctx, resumeClaimKey{}, resumeClaim{owner: owner, id: id, historySeq: claimed.historySeq})
	go s.executeChatTurn(ctx, authn.Claims, claimed.chatTurnRequest, report, job, attachments, releaseUploads, stop, continuation)
	respondJSON(w, http.StatusAccepted, claimed)
}

type resumeClaimKey struct{}

// resumeClaim names the turn a resume claimed and the newest stored message it started from.
type resumeClaim struct {
	owner, id  string
	historySeq uint64
}

// errResumeOvertaken stops a resumed run whose conversation took a newer message while it waited.
// startedFrom checks a turn's stored history once it holds the conversation. A fresh turn
// records the newest stored message; a resume stops if the shared transcript has gained one
// since, for example a message answered through another gateway node. A resume needs the
// shared transcript itself: a local fallback cannot show that no newer message exists.
func (s *Server) startedFrom(ctx context.Context, owner string, prior Transcript) error {
	var newest uint64
	for _, m := range prior.Messages {
		newest = max(newest, m.Seq)
	}
	if claim, ok := ctx.Value(resumeClaimKey{}).(resumeClaim); ok {
		if prior.unchecked {
			return errResumeUnchecked
		}
		if newest > claim.historySeq {
			return errResumeOvertaken
		}
		return nil
	}
	if id, ok := ctx.Value(retainedTurnKey{}).(string); ok {
		s.chatTurns.noteHistory(owner, id, newest)
	}
	return nil
}

// retainedTurnKey carries the retained turn's id to the paths that start it.
type retainedTurnKey struct{}

var errResumeOvertaken = status.Error(codes.Aborted, "This conversation moved on, so the reply was not resumed. Review the conversation and send a new message.")

var errResumeUnchecked = status.Error(codes.Unavailable, "The conversation's history could not be checked, so the reply was not resumed. Review the conversation and send a new message.")

// resumeOvertaken reports, once the resumed run holds the conversation's lease, whether a
// fresh turn started after the claim.
func (s *Server) resumeOvertaken(ctx context.Context) bool {
	claim, ok := ctx.Value(resumeClaimKey{}).(resumeClaim)
	return ok && s.chatTurns.movedOn(claim.owner, claim.id)
}

// failResume ends a turn the resume already claimed: it fails with the fixed text, the
// decode detail reaches only the log, and the claim's cancel, uploads and wait group are released.
func (s *Server) failResume(w http.ResponseWriter, owner, id string, stop context.CancelFunc, releaseUploads func(), err error) {
	_ = s.chatTurns.event(owner, id, "error", chatErrorData(chatResumeFailed))
	stop()
	releaseUploads()
	s.chatTurns.wg.Done()
	s.log.Error("chat checkpoint resume failed", "turn", id, "err", err)
	s.jsonErr(w, http.StatusInternalServerError, chatResumeFailed)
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
	ctx, stop := s.chatTurnContext(authn)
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
		go s.executeChatTurn(ctx, authn.Claims, request, report, job, attachments, releaseUploads, stop, nil)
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
		if errors.Is(err, hearth.ErrLocalOnlyChat) {
			s.jsonErr(w, http.StatusConflict, "local-only jobs cannot be discussed in chat yet")
			return "", false
		}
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
		if errors.Is(err, hearth.ErrLocalOnlyChat) {
			s.jsonErr(w, http.StatusConflict, "local-only jobs cannot be discussed in chat yet")
			return botChatJob{}, false
		}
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

func (s *Server) executeChatTurn(ctx context.Context, claims *types.Claims, request chatTurnRequest, report string, job botChatJob, attachments []types.Attachment, releaseUploads func(), stop context.CancelFunc, resume *turn.Continuation) {
	defer s.chatTurns.wg.Done()
	defer stop()
	defer releaseUploads()
	if s.localCheckpoints() && s.chatTurns.dir != "" {
		ctx = turn.WithCheckpointSink(ctx, func(checkpoint *pb.Continuation) error {
			return s.chatTurns.checkpoint(claims.UserID, request.ID, checkpoint)
		})
		ctx = context.WithValue(ctx, retainedTurnKey{}, request.ID)
	}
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
		raw, err := protojson.Marshal(payload)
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
			err = s.runBotChat(ctx, claims, request.Bot, request.Message, report, job, attachments, func() (chatEmitter, error) { return emit, nil }, resume)
		default:
			var result messageResponse
			result, err = s.runConsoleChat(ctx, claims, messageRequest{Message: request.Message, SessionID: request.SessionID, TurnID: request.ID}, attachments, func() chatResponder { return &retainedResponder{emit: emit} }, resume)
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
		if turn.State == "waiting" {
			message = approvalCancelledReply
		}
		if err != nil {
			s.log.Warn("retained chat turn interrupted", "turn", request.ID, "err", err)
			if turn.State != "waiting" {
				message = "The reply was interrupted. Review the conversation before sending again; actions may already have run."
			}
			// A lost lease has fixed text, so the reader can see why the reply stopped.
			switch {
			case leaseLost(ctx, err):
				message = "The reply was interrupted: " + ErrLeaseLost.Error() + ". Review the conversation before sending again; actions may already have run."
			case errors.Is(err, errResumeOvertaken), errors.Is(err, errResumeUnchecked):
				message = status.Convert(err).Message()
			}
		}
		// Only a shutting-down journal interrupts a reply so it can be resumed. A
		// timeout or credential expiry is an ordinary failure, and a lost lease
		// means another node may own the conversation, so neither offers a resume.
		event := "error"
		if s.chatTurns.isClosed() && !leaseLost(ctx, err) {
			event = "interrupted"
		}
		if saveErr := s.chatTurns.event(claims.UserID, request.ID, event, chatErrorData(message)); saveErr != nil {
			s.log.Error("chat journal final write failed", "err", saveErr)
		}
	}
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

// leaseLost reports a lost conversation lease, locally or as the remote console's Aborted status.
func leaseLost(ctx context.Context, err error) bool {
	if errors.Is(err, ErrLeaseLost) || errors.Is(context.Cause(ctx), ErrLeaseLost) {
		return true
	}
	st, ok := status.FromError(err)
	return ok && st.Code() == codes.Aborted && strings.HasPrefix(st.Message(), ErrLeaseLost.Error())
}

// conversationCleared reports a hob conversation whose stored transcript is
// empty, as after New chat. The chat journal is kept per server, so another
// server may still hold the last exchange from before the reset.
func (s *Server) conversationCleared(ctx context.Context, ref SessionRef) bool {
	if s.conv == nil || s.conv.durable == nil {
		return false
	}
	t, err := s.conv.durable.LoadTranscript(ctx, ref)
	if errors.Is(err, types.ErrNotFound) {
		return true
	}
	return err == nil && len(t.Messages) == 0 && t.Summary == ""
}

// clearedDiscovery keeps only a turn still running; a finished one belongs to the cleared conversation.
func clearedDiscovery(found chatDiscovery) chatDiscovery {
	if found.Turn != nil && activeChatTurn(found.Turn.State) {
		return chatDiscovery{Turn: found.Turn}
	}
	return chatDiscovery{}
}
