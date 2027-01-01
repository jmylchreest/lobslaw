package gateway

import (
	"context"
	"errors"
	"strings"
	"sync"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type chatResponder interface {
	Responder
	Streaming() bool
	event(string, any) error
	Close()
}

const anonymousApprovalGuidance = "approval requires an authenticated caller; retry with a bearer token and Accept: text/event-stream"

func callerCannotAnswerPrompts(claims *types.Claims) bool {
	return claims == nil || claims.UserID == "" || claims.UserID == types.AnonymousUserID
}

// runOrResume carries a checkpoint's spend, narrowest restrictions and risk flags into a resumed turn.
func (s *Server) runOrResume(ctx context.Context, req turn.Request, resume *turn.Continuation) (*turn.Response, error) {
	if resume == nil {
		return s.runner.Run(ctx, req)
	}
	req.Spent = resume.Request.Spent
	req.RoutingFloor = turn.StrongerFloor(req.RoutingFloor, resume.Request.RoutingFloor)
	req.WorkRestrictions = turn.CombineRestrictions(resume.Request.WorkRestrictions, req.WorkRestrictions)
	// A checkpoint resume is not an approval: keep the caps and carry the checkpoint's risk flags.
	req.CheckpointResume = true
	req.UntrustedExposure = req.UntrustedExposure || resume.Request.UntrustedExposure
	req.ConnectorProvenance = turn.CombineProvenance(req.ConnectorProvenance, resume.Request.ConnectorProvenance)
	return s.runner.Resume(ctx, req, resume.Messages)
}

// startSessionTurn runs once a turn holds its session's lease. A resume stops if a fresh
// message overtook it, and never folds a batch: its message already lives in the checkpoint
// transcript. A fresh turn takes the batched messages and, since the conversation moves on,
// retires any interrupted reply's checkpoint.
func (s *Server) startSessionTurn(ctx context.Context, userID string, req *messageRequest, batch []string, resumed bool) error {
	if resumed {
		if s.resumeOvertaken(ctx) {
			return errResumeOvertaken
		}
		return nil
	}
	if len(batch) > 1 {
		req.Message = strings.Join(batch, "\n")
	}
	if err := s.chatTurns.supersede(userID, "", req.SessionID); err != nil {
		return status.Error(codes.Internal, "chat journal unavailable")
	}
	return nil
}

func (s *Server) runConsoleChat(reqCtx context.Context, claims *types.Claims, req messageRequest, attachments []types.Attachment, begin func() chatResponder, resume *turn.Continuation) (messageResponse, error) {
	if err := reqCtx.Err(); err != nil {
		return messageResponse{}, consoleRPCError(err)
	}
	if s.runner == nil {
		return messageResponse{}, status.Error(codes.Unavailable, "agent not configured on this node")
	}
	userID := ""
	if claims != nil {
		userID = claims.UserID
	}
	var sessionRef SessionRef
	var prior Transcript
	if req.SessionID != "" {
		if err := validateSessionID(req.SessionID); err != nil {
			return messageResponse{}, status.Error(codes.InvalidArgument, err.Error())
		}
		sessionRef = SessionRef{
			Channel:   "rest",
			ChannelID: restSessionID(userID, req.SessionID),
			UserID:    userID,
		}
		// Serialise turns on this session for the same reason the
		// Telegram path does: Load → run → Append is not atomic, and
		// each request is its own goroutine. Only sessioned requests
		// need it — a session-less call has no transcript to corrupt.
		lease, disposition := s.chatLease(reqCtx, cacheKey(sessionRef), req.TurnID, req.Message, len(attachments) > 0, resume != nil)
		switch disposition {
		case Folded:
			// Another in-flight turn absorbed this message and will
			// answer for it. Unlike a chat channel, an HTTP caller is
			// waiting on this response, so say so rather than hanging
			// up silently.
			return messageResponse{}, errChatFolded
		case Dropped:
			return messageResponse{}, status.Error(codes.Aborted, "a turn is already running for this session")
		}
		defer lease.Release()
		reqCtx = lease.Context()

		if err := s.startSessionTurn(reqCtx, userID, &req, lease.Batch, resume != nil); err != nil {
			return messageResponse{}, err
		}

		prior = s.conv.Load(reqCtx, sessionRef)
		if err := s.startedFrom(reqCtx, userID, prior); err != nil {
			return messageResponse{}, err
		}
		s.log.Debug("rest: conversation history loaded",
			"turn_id", req.TurnID,
			"session_id", req.SessionID,
			"prior_messages", len(prior.Messages),
			"summarised", prior.Summary != "")
	}

	agentReq := turn.Request{
		Attachments:         attachments,
		Message:             req.Message,
		Claims:              claims,
		TurnID:              req.TurnID,
		Model:               req.Model,
		Caps:                s.cfg.DefaultBudget.Caps(),
		ConversationHistory: prior.Messages,
		ConversationSummary: prior.Summary,
		WorkRestrictions:    turn.CombineRestrictions(turn.RestrictionsFrom(reqCtx), &pb.WorkRestrictions{LocalOnly: prior.LocalOnly}),
		UntrustedExposure:   prior.UntrustedExposure,
		ConnectorProvenance: prior.ConnectorProvenance,
		Channel:             sessionRef.Channel,
		ChannelID:           sessionRef.ChannelID,
		BotID:               s.resolveTeamBot(reqCtx, sessionRef.Channel, sessionRef.ChannelID, userID),
	}

	// Responsiveness, shared with Telegram. The visible half needs an
	// SSE client; the hard timeout applies either way, and REST had
	// none — a stalled provider hung the request until the client gave
	// up.
	//
	// turnCtx, not reqCtx, for the rest of this handler: the
	// confirmation resume loop below re-enters the agent, and a turn
	// that stalls after approval should hit the same cap as one that
	// stalls before it.
	responder := begin()
	// A queued notice tells the chat how many requests are ahead; -1 means started.
	queuedCtx, stopQueue := queueNotices(reqCtx, func(ahead int) {
		if ahead < 0 {
			_ = responder.event("started", &pb.ConsoleProgress{TurnId: req.TurnID})
			return
		}
		_ = responder.event("queued", &pb.ConsoleProgress{TurnId: req.TurnID, Ahead: int32(ahead)})
	})
	defer stopQueue()
	turnCtx, stopGuards := startResponsiveness(queuedCtx, responder, ResponsivenessConfig{
		TypingInterval: s.cfg.TypingInterval,
		InterimTimeout: s.cfg.InterimTimeout,
		HardTimeout:    s.cfg.HardTimeout,
		Soul:           s.cfg.Soul,
	})
	defer stopGuards()

	resp, err := s.runOrResume(turnCtx, agentReq, resume)
	err = leaseExecutionError(turnCtx, err)
	if err != nil {
		s.log.Error("agent error", "turn_id", req.TurnID, "err", err)
		stopGuards()
		responder.Close()
		return messageResponse{}, consoleRPCError(err)
	}

	// Captured before the resume loop replaces resp: resumption only
	// ever appends, so the original boundary still marks the start of
	// the whole turn once it finishes.
	turnStart := resp.TurnStartIndex

	// Auto-resume loop: when a streaming turn returns NeedsConfirmation AND
	// the registry is wired, register a prompt, long-poll Wait until
	// the user resolves it (or the TTL fires), then either resume the
	// turn with a lifted budget (Approved) or stop with a deny reply
	// (Denied / TimedOut). The resumed turn may itself hit a fresh
	// confirmation; we loop until the agent returns a plain reply or
	// the user refuses. A nil registry leaves resp unchanged — older
	// clients that don't understand prompt_id still see the reason in
	// the response body.
	var approvals []*pb.ConsoleConfirmation
	var lastPromptID string
	for resp.NeedsConfirmation && responder.Streaming() && s.cfg.Prompts != nil && !callerCannotAnswerPrompts(claims) {
		ttl := s.cfg.ConfirmationTTL
		if ttl <= 0 {
			ttl = DefaultPromptTTL
		}
		// The streaming caller holds the connection open, so this handler
		// resumes the turn itself and does not need the continuation
		// carried. Action and resource still are: they are what a
		// "session" or "always" answer records a grant against.
		p, perr := s.cfg.Prompts.Create(NewPrompt{
			KeepWaiting: true,
			TurnID:      req.TurnID,
			Reason:      resp.ConfirmationReason,
			Preview:     resp.ConfirmationPreview,
			Channel:     "rest",
			SessionID:   req.SessionID,
			TTL:         ttl,
			Action:      resp.ConfirmationAction,
			Resource:    resp.ConfirmationResource,
			RaisedFor:   userID,
		})
		if perr != nil {
			s.log.Warn("rest: prompt registration failed — returning confirmation as-is", "err", perr)
			break
		}
		lastPromptID = p.ID
		if err := responder.Prompt(turnCtx, Confirmation{ID: p.ID, Reason: resp.ConfirmationReason,
			Preview: resp.ConfirmationPreview, Action: resp.ConfirmationAction, Resource: resp.ConfirmationResource}); err != nil {
			s.log.Warn("rest: send confirmation", "err", err)
			s.cancelPrompt(p)
			break
		}

		decision, werr := s.cfg.Prompts.Wait(turnCtx, p.ID)
		werr = leaseExecutionError(turnCtx, werr)
		if werr != nil {
			s.cancelPrompt(p)
			resp.Reply = approvalCancelledReply
			resp.NeedsConfirmation = false
			s.log.Warn("rest: prompt wait aborted",
				"prompt_id", p.ID, "turn_id", req.TurnID, "err", werr)
			if errors.Is(werr, ErrLeaseLost) {
				stopGuards()
				responder.Close()
				return messageResponse{}, consoleRPCError(werr)
			}
			break
		}
		approvals = append(approvals, resolvedChatApproval(p, decision))
		if decision != PromptApproved {
			resp.Reply = approvalDeniedReply
			if decision == PromptTimedOut {
				resp.Reply = approvalCancelledReply
			}
			resp.NeedsConfirmation = false
			resp.ConfirmationReason = ""
			break
		}

		// Approved: lift caps and re-enter. resp.Messages carries the
		// conversation at the moment the original turn stopped.
		//
		// The turn approval is the policy half of the same idea: the
		// operation the user just answered for does not get asked again
		// inside the turn they answered it in.
		// The answer is already spent, so a gone client must not stop the approved work.
		if err := responder.event("started", &pb.ConsoleProgress{TurnId: req.TurnID}); err != nil {
			s.log.Warn("rest: sending approval answer", "err", err)
		}
		agentReq = continuationRequest(agentReq, resp)
		resumeCtx := turn.WithTurnApproval(turnCtx, resp.ConfirmationAction, resp.ConfirmationResource)
		resumed, rerr := s.runner.Resume(resumeCtx, agentReq, resp.Messages)
		rerr = leaseExecutionError(resumeCtx, rerr)
		if rerr != nil {
			s.log.Error("rest: resume after approval failed",
				"turn_id", req.TurnID, "err", rerr)
			stopGuards()
			responder.Close()
			return messageResponse{}, consoleRPCError(rerr)
		}
		// Preserve prior tool calls in the cumulative response.
		resumed.ToolCalls = append(resp.ToolCalls, resumed.ToolCalls...)
		resp = resumed
	}

	// Persisted after the confirmation loop so an approved-and-resumed
	// turn is recorded once, complete, rather than twice in halves.
	if req.SessionID != "" {
		newTurn := chatApprovalMessages(resp, turnStart, approvals)
		s.conv.Append(responseContext(reqCtx, resp), sessionRef, req.TurnID, newTurn)
	}

	confirmationReason := resp.ConfirmationReason
	if resp.NeedsConfirmation && responder.Streaming() && callerCannotAnswerPrompts(claims) {
		confirmationReason += "; " + anonymousApprovalGuidance
	}
	out := messageResponse{
		Approvals: approvals,
		// Appended after the transcript was persisted above, and to
		// the outbound text only. A notice recorded as an assistant
		// message is one the model reads next turn and reasons about.
		Reply: s.cfg.Notices.Append(reqCtx, "rest",
			sessionRef.ChannelID, noticeSubject(claims), resp.Reply),
		ContextUsage:       resp.ContextUsage,
		NeedsConfirmation:  resp.NeedsConfirmation,
		ConfirmationReason: confirmationReason,
		PromptID:           lastPromptID,
		TurnID:             req.TurnID,
		Budget: budgetStateJSON{
			ToolCalls:   resp.BudgetState.ToolCalls,
			SpendUSD:    resp.BudgetState.SpendUSD,
			EgressBytes: resp.BudgetState.EgressBytes,
		},
	}
	for _, tc := range resp.ToolCalls {
		out.ToolCalls = append(out.ToolCalls, toolCallJSON{
			ExecutionStatus: tc.ExecutionStatus,
			CallID:          tc.CallID,
			ToolName:        tc.ToolName,
			Args:            tc.Args,
			Output:          tc.Output,
			ExitCode:        tc.ExitCode,
			Error:           tc.Error,
		})
	}

	// Timers off and the responder closed BEFORE the body is written,
	// so a typing tick that fires at exactly the wrong moment cannot
	// interleave itself into the response.
	stopGuards()
	responder.Close()

	return out, nil
}

// queueNotices attaches a queue notice that delivers through send until stop
// returns. The limiter delivers asynchronously, so stop keeps a late notice from
// writing to a response whose handler has already finished.
func queueNotices(ctx context.Context, send func(ahead int)) (context.Context, func()) {
	var mu sync.Mutex
	stopped := false
	notice := func(ahead int) {
		mu.Lock()
		defer mu.Unlock()
		if !stopped {
			send(ahead)
		}
	}
	return turn.WithQueueNotice(ctx, notice), func() {
		mu.Lock()
		defer mu.Unlock()
		stopped = true
	}
}
