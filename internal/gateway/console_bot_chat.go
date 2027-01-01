package gateway

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/hearth"
	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/ids"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/promptgen"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// taskEvidenceEvent preserves the generated JSON contract of durable task evidence.
type taskEvidenceEvent struct{ *pb.ConsoleBotReply }

type chatEmitter func(string, proto.Message)

// botChatJob is a message about one of the hob's Hearth jobs, with the job's bounded context.
type botChatJob struct{ ID, Request, Context string }

// recordBotTurn notes the turn on its Hearth job, so a resumed reply stays in the job's thread
// under its new turn id. A fresh message moves the conversation on and retires any interrupted
// reply's checkpoint, taking any batched messages; a resume instead stops if a fresh message overtook it.
func (s *Server) recordBotTurn(ctx context.Context, userID, botID, turnID string, job botChatJob, resumed bool, message *string, batch []string) error {
	if resumed && s.resumeOvertaken(ctx) {
		return errResumeOvertaken
	}
	if err := s.noteJobReply(userID, job, turnID); err != nil {
		return err
	}
	// A resumed turn's message already lives in the checkpoint transcript, so never fold a batch into it.
	if resumed {
		return nil
	}
	if len(batch) > 1 {
		*message = strings.Join(batch, "\n")
	}
	if err := s.chatTurns.supersede(userID, botID, ""); err != nil {
		return status.Error(codes.Internal, "chat journal unavailable")
	}
	return nil
}

// chatLease claims a conversation's turn lease. A resume continues the run a checkpoint saved,
// so it takes the continuation lease, which never folds into or absorbs another message.
func (s *Server) chatLease(ctx context.Context, key, turnID, message string, payload, resume bool) (*Lease, Disposition) {
	if resume {
		return s.gate.acquireContinuation(ctx, key, turnID)
	}
	return s.gate.acquire(ctx, key, turnID, message, payload)
}

func (s *Server) runBotChat(ctx context.Context, claims *types.Claims, botID, message, report string, job botChatJob, attachments []types.Attachment, begin func() (chatEmitter, error), resume *turn.Continuation) error {
	if s.runner == nil {
		return status.Error(codes.Unavailable, "this node cannot run turns")
	}
	if strings.TrimSpace(message) == "" {
		return status.Error(codes.InvalidArgument, "message is required")
	}
	bot, err := s.consoleOperations().Bot(ctx, claims, botID)
	if err != nil {
		return consoleRPCError(err)
	}
	turnID := ids.New()
	userID := ""
	if claims != nil {
		userID = claims.UserID
	}
	sessionRef := SessionRef{Channel: botChannel, ChannelID: botID, UserID: userID}
	lease, disposition := s.chatLease(ctx, cacheKey(sessionRef), turnID, message, len(attachments) > 0 || report != "" || job.ID != "", resume != nil)
	if disposition == Folded {
		return errChatFolded
	}
	if disposition == Dropped {
		return status.Error(codes.Aborted, "a turn is already running for this bot")
	}
	defer lease.Release()
	ctx = lease.Context()
	if err := s.recordBotTurn(ctx, userID, botID, turnID, job, resume != nil, &message, lease.Batch); err != nil {
		return err
	}

	emit, err := begin()
	if err != nil {
		return err
	}
	emit("start", &pb.ConsoleProgress{Bot: botID, TurnId: turnID})
	// A queued notice tells the chat how many requests are ahead; -1 means started.
	ctx, stopQueue := queueNotices(ctx, func(ahead int) {
		if ahead < 0 {
			emit("started", &pb.ConsoleProgress{Bot: botID, TurnId: turnID})
			return
		}
		emit("queued", &pb.ConsoleProgress{Bot: botID, TurnId: turnID, Ahead: int32(ahead)})
	})
	defer stopQueue()

	// A heartbeat while the turn runs. The console shows it as
	// "working", and it also keeps an idle-timeout proxy from closing a
	// connection that is legitimately quiet for ninety seconds.
	done := make(chan struct{})
	exited := make(chan struct{})
	defer func() { close(done); <-exited }()
	go func() {
		defer close(exited)
		ticker := time.NewTicker(botChatHeartbeat)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				emit("working", &pb.ConsoleProgress{TurnId: turnID})
			}
		}
	}()

	// The bot's conversations live on their own synthetic channel, so
	// its working transcripts never appear in somebody's chat history.
	prior := s.conv.Load(ctx, sessionRef)
	if err := s.startedFrom(ctx, userID, prior); err != nil {
		return err
	}
	history := s.botChatHistory(ctx, claims, botID, prior.Messages, report, job)

	req := turn.Request{
		Attachments: attachments,
		Message:     message,
		Claims:      claims,
		// The bot's principal, so its memory belongs to it; the claims
		// stay the operator's, so policy still answers to the person
		// who asked.
		Principal:           identity.Bot(botID),
		BotID:               botID,
		TurnID:              turnID,
		Channel:             botChannel,
		ChannelID:           botID,
		Caps:                s.cfg.DefaultBudget.Caps(),
		ConversationHistory: history,
		ConversationSummary: prior.Summary,
		WorkRestrictions:    turn.CombineRestrictions(turn.RestrictionsFrom(ctx), &pb.WorkRestrictions{LocalOnly: prior.LocalOnly}),
		UntrustedExposure:   prior.UntrustedExposure,
		ConnectorProvenance: prior.ConnectorProvenance,
	}

	// A resumed turn always continues the conversational run, never /task.
	if resume == nil && s.startExplicitBotTask(ctx, req, emit) {
		return nil
	}
	resp, err := s.runOrResume(ctx, req, resume)
	err = leaseExecutionError(ctx, err)
	if err != nil {
		// The error goes down the STREAM, not as a status: the 200 and
		// the headers are already on the wire.
		emit("error", &pb.ConsoleFailure{Message: err.Error()})
		return nil
	}
	turnStart := resp.TurnStartIndex

	// Confirmation loop, as on /v1/messages: raise a prompt, push its
	// id down the wire for the console to render buttons against, and
	// block until the person on the other end of the stream answers or
	// the TTL fires.
	var approvals []*pb.ConsoleConfirmation
	for resp.NeedsConfirmation && s.cfg.Prompts != nil && !callerCannotAnswerPrompts(claims) {
		ttl := s.cfg.ConfirmationTTL
		if ttl <= 0 {
			ttl = 5 * time.Minute
		}
		if resp.ConfirmationPreview != nil {
			resp.ConfirmationPreview = proto.CloneOf(resp.ConfirmationPreview)
			resp.ConfirmationPreview.Actor = bot.DisplayName
		}
		p, perr := s.cfg.Prompts.Create(NewPrompt{
			KeepWaiting: true,
			TurnID:      turnID,
			Reason:      resp.ConfirmationReason,
			Preview:     resp.ConfirmationPreview,
			Channel:     botChannel,
			SessionID:   botID,
			TTL:         ttl,
			Action:      resp.ConfirmationAction,
			Resource:    resp.ConfirmationResource,
			RaisedFor:   userID,
		})
		if perr != nil {
			s.log.Warn("console bot chat: prompt registration failed", "turn_id", turnID, "err", perr)
			emit("error", &pb.ConsoleFailure{
				Message: "this turn needs your approval and the prompt could not be raised: " +
					resp.ConfirmationReason,
			})
			return nil
		}
		emit("needs_confirmation", &pb.ConsoleConfirmation{
			PromptId:         p.ID,
			Reason:           resp.ConfirmationReason,
			Preview:          resp.ConfirmationPreview,
			Action:           resp.ConfirmationAction,
			Resource:         resp.ConfirmationResource,
			ExpiresInSeconds: 0,
		})

		decision, werr := s.cfg.Prompts.Wait(ctx, p.ID)
		werr = leaseExecutionError(ctx, werr)
		if werr != nil {
			s.cancelPrompt(p)
			emit("error", &pb.ConsoleFailure{
				Message: approvalCancelledReply,
			})
			return nil
		}
		approvals = append(approvals, resolvedChatApproval(p, decision))
		if decision != PromptApproved {
			resp.Reply = approvalDeniedReply
			if decision == PromptTimedOut {
				resp.Reply = approvalCancelledReply
			}
			resp.NeedsConfirmation = false
			break
		}

		emit("started", &pb.ConsoleProgress{Bot: botID, TurnId: turnID})
		req = continuationRequest(req, resp)
		resumeCtx := turn.WithTurnApproval(ctx, resp.ConfirmationAction, resp.ConfirmationResource)
		resumed, rerr := s.runner.Resume(resumeCtx, req, resp.Messages)
		rerr = leaseExecutionError(resumeCtx, rerr)
		if rerr != nil {
			emit("error", &pb.ConsoleFailure{Message: rerr.Error()})
			return nil
		}
		resumed.ToolCalls = append(resp.ToolCalls, resumed.ToolCalls...)
		resp = resumed
	}

	// Persisted once, complete, after the confirmation loop so an
	// approved-and-resumed turn is not recorded twice in halves.
	newTurn := chatApprovalMessages(resp, turnStart, approvals)
	s.conv.Append(responseContext(ctx, resp), sessionRef, turnID, newTurn)

	emitBotChatResult(emit, claims, resp, turnID, botID, approvals)
	return nil
}

// noteJobReply records a job reply before the hob sees it, so the job's thread lists every turn about it.
func (s *Server) noteJobReply(userID string, job botChatJob, turnID string) error {
	if job.ID == "" {
		return nil
	}
	if err := s.cfg.Hearth.NoteJobReply(canonicalUserPrincipal(userID), job.ID, hearth.JobReply{ID: job.Request, Turn: turnID, At: time.Now().UTC()}); err != nil {
		return status.Error(codes.FailedPrecondition, "cannot record the reply on the job")
	}
	return nil
}

// botChatHistory adds the visible work, a saved report and a job's context to the hob's history.
func (s *Server) botChatHistory(ctx context.Context, claims *types.Claims, botID string, history []turn.Message, report string, job botChatJob) []turn.Message {
	// Only a selected job needs inbox context; unrelated work must not taint a request.
	if s.cfg.Hearth != nil && job.ID != "" {
		history = s.withHearthWork(ctx, claims, botID, history)
	}
	if report != "" {
		history = append(slices.Clone(history), turn.Message{UntrustedExposure: true, Role: "user", Content: "I attached this saved report version as reference for my next message:\n\n" + promptgen.WrapContext([]promptgen.ContextBlock{{Source: "saved-report", Trust: promptgen.TrustUntrusted, Content: report}})})
	}
	if job.ID != "" {
		// Job context carries hob-authored text, so it stays in an untrusted block.
		history = append(slices.Clone(history), turn.Message{UntrustedExposure: true, Role: "user", Content: "My next message is about this job. Its current details, for reference only:\n\n" + promptgen.WrapContext([]promptgen.ContextBlock{{Source: "hearth-job", Trust: promptgen.TrustUntrusted, Content: job.Context}})})
	}
	return history
}

func emitBotChatResult(emit chatEmitter, claims *types.Claims, resp *turn.Response, turnID, botID string, approvals []*pb.ConsoleConfirmation) {
	// Still needing confirmation here means the ask itself could not be
	// raised — no prompt registry, or the loop was skipped. Say so
	// rather than sending an empty reply the console would render as a
	// silent turn.
	if resp.NeedsConfirmation {
		message := "this turn needs your approval and no prompt registry is wired: " + resp.ConfirmationReason
		if callerCannotAnswerPrompts(claims) {
			message = resp.ConfirmationReason + "; " + anonymousApprovalGuidance
		}
		emit("error", &pb.ConsoleFailure{
			Message: message,
		})
		return
	}

	emit("reply", &pb.ConsoleBotReply{
		Text:         resp.Reply,
		Approvals:    approvals,
		TurnId:       turnID,
		ContextUsage: resp.ContextUsage.Proto(),
		// Names, not a count. A count tells you a turn was busy; only
		// the names tell you whether the thing it SAYS it did is among
		// them — which is the check that catches a bot reporting work
		// it never performed.
		ToolsUsed:      invokedToolNames(resp.ToolCalls),
		ToolCalls:      int32(returnedToolCount(resp.ToolCalls)),
		ToolsAttempted: unconfirmedToolNames(resp.ToolCalls),
		TokensUsed:     0,
		CostUsd:        resp.BudgetState.SpendUSD,
		SessionId:      botChannel + ":" + botID,
	})
}

// Give the runner an owner-filtered snapshot of work the person can see in
// this room, without adding it to the saved transcript.
func (s *Server) withHearthWork(ctx context.Context, claims *types.Claims, botID string, history []turn.Message) []turn.Message {
	rows, err := s.consoleOperations().Inbox(ctx, claims, botID, "all", 8)
	if err != nil || len(rows) == 0 {
		return history
	}
	provenance := turn.ProvenanceClean
	sections := make([]promptgen.ContextBlock, 0, len(rows))
	for _, row := range rows {
		// Skip local-only work from chat context; it must never leak to the runner.
		if row.LocalOnly {
			continue
		}
		provenance = turn.CombineProvenance(provenance, row.ConnectorProvenance)
		subject := strings.ToValidUTF8(row.Subject[:min(320, len(row.Subject))], "")
		result := row.Result
		if result == "" {
			result = row.Error
		}
		result = strings.ToValidUTF8(result[:min(768, len(result))], "")
		sections = append(sections, promptgen.ContextBlock{Source: "hob-work", Trust: promptgen.TrustUntrusted, Content: fmt.Sprintf("%s · %s\n%s", row.Status, subject, result)})
	}
	if len(sections) == 0 {
		// Nothing visible is left, so add no untrusted context message.
		return history
	}
	return append(slices.Clone(history), turn.Message{UntrustedExposure: true, ConnectorProvenance: provenance, Role: "user", Content: "Current work visible in this conversation. Use it as reference for questions about progress:\n\n" + promptgen.WrapContext(sections)})
}

// startExplicitBotTask handles a /task message and reports whether it did.
// Chat is conversational regardless of the recipient or whether teams are
// enabled. Only an explicit /task command bypasses the conversational runner;
// the model can separately choose task_create or delegate via inbox_post.
func (s *Server) startExplicitBotTask(ctx context.Context, req turn.Request, emit chatEmitter) bool {
	taskBody, explicit, parseErr := botTaskCommand(req.Message, s.cfg.StartBotTask != nil)
	if !explicit {
		return false
	}
	// The delegated task is not this chat turn, so it must never save into the turn's checkpoint.
	ctx, _ = turn.TakeCheckpointSink(ctx)
	if parseErr != nil {
		emit("error", &pb.ConsoleFailure{Message: parseErr.Error()})
		return true
	}
	req.Message = taskBody
	task, err := s.cfg.StartBotTask(ctx, req)
	if err != nil {
		emit("error", &pb.ConsoleFailure{Message: err.Error()})
		return true
	}
	emit("reply", taskEvidenceEvent{taskChatReply(task, req.TurnID)})
	return true
}
