package compute

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jmylchreest/lobslaw/internal/lifecycle"
	"github.com/jmylchreest/lobslaw/internal/promptguard"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// The review fork: once a reply is assembled or a task commits, ask
// whether the evidence contains a reusable lesson.
//
// Everything here is behind the reply, on a bounded background
// context, with failures logged and swallowed — the same pattern
// maybeIngestTurn already establishes. A learning side effect must
// never cost somebody their answer.

// Tool calls and chat turns are separate signals: a long tool-driven
// workflow and a correction that emerges in conversation can both
// teach a reusable procedure.
const (
	defaultSkillToolIterations = 10
	defaultMemoryTurnInterval  = 10
	maxConcurrentReviews       = 2
	maxReviewConversations     = 1024
	reviewConversationIdle     = 30 * time.Minute

	// reviewTimeout bounds the fork. Generous, because it replays a
	// conversation, and bounded because nothing downstream is waiting
	// for it — a fork still running when the next turn arrives is
	// spending tokens on a conversation that has moved on.
	reviewTimeout = 90 * time.Second
)

// ArtefactKind mirrors the self-taught kinds without importing the
// memory package.
const (
	ArtefactSkill     = "skill"
	ArtefactProcedure = "procedure"
)

// ProposedArtefact is what a review decided to keep.
type ProposedArtefact struct {
	Kind        string
	Name        string
	Description string
	Body        string
	TurnID      string
	SessionID   string
	Owner       string

	// Refines names an existing artefact this improves. Empty means a
	// new one — and then Distinct must be true if the store finds a
	// near-duplicate.
	Refines   string
	Rationale string
	Distinct  bool
}

// ArtefactSummary is one existing artefact, as the fork sees it when
// deciding whether it is about to duplicate something.
type ArtefactSummary struct {
	ID          string
	Name        string
	Description string
}

// ArtefactStore is the fork's only write target.
//
// Narrow on purpose. The fork's authority is "write on the self-taught
// namespace and nothing else", and an interface that can only do that
// makes the claim structural rather than a policy rule somebody has to
// keep enforcing.
type ArtefactStore interface {
	// Existing lists what is already stored, so the fork can name a
	// refinement target rather than inventing a near-duplicate.
	Existing(kind, owner string) ([]ArtefactSummary, error)
	// Propose records the artefact.
	Propose(ctx context.Context, a ProposedArtefact) error
}

// ReviewConfig wires the fork.
type ReviewConfig struct {
	Roles  *RoleMap
	Store  ArtefactStore
	Logger *slog.Logger

	// The review provider sees conversation data, so it must meet the
	// same deployment trust floor as the live agent.
	ProviderTier types.TrustTier
	TrustFloor   func() types.TrustTier

	// SkillToolIterations and MemoryTurnInterval override the
	// defaults. Zero takes the default; negative disables that axis.
	SkillToolIterations int
	MemoryTurnInterval  int

	// Background runs the fork so node shutdown waits for it; nil leaves it untracked.
	Background *lifecycle.Group
}

// ReviewFork decides whether a turn taught anything.
type ReviewFork struct {
	cfg ReviewConfig
	log *slog.Logger

	// Cadence is best-effort and node-local. Only proposals need Raft.
	mu            sync.Mutex
	conversations map[reviewConversation]reviewCadence
	slots         chan struct{}
}

type reviewConversation struct{ owner, channel, id string }

type reviewCadence struct {
	turns     int
	toolCalls int
	lastSeen  time.Time
}

func NewReviewFork(cfg ReviewConfig) (*ReviewFork, error) {
	if cfg.Roles == nil {
		return nil, fmt.Errorf("review: a RoleMap is required")
	}
	if cfg.Store == nil {
		return nil, fmt.Errorf("review: a store is required; the fork must have somewhere to write")
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	return &ReviewFork{cfg: cfg, log: cfg.Logger, conversations: make(map[reviewConversation]reviewCadence), slots: make(chan struct{}, maxConcurrentReviews)}, nil
}

// reviewAxes is what a turn qualified for.
type reviewAxes struct {
	skills       bool
	conversation bool
	completedJob bool
}

func (r reviewAxes) any() bool { return r.skills || r.conversation || r.completedJob }

// shouldReview decides whether this turn is worth a fork, and on which
// axis.
func (f *ReviewFork) shouldReview(req ProcessMessageRequest, toolCalls int) reviewAxes {
	owner := ownerOf(req)
	if f == nil || req.IsReviewFork || req.Channel == "" || req.SharedConversation || owner == "" {
		return reviewAxes{}
	}

	skills, conversation := f.skillThreshold(), f.memoryThreshold()
	if req.ChannelID == "" {
		return reviewAxes{skills: skills > 0 && toolCalls >= skills}
	}
	if conversation == 0 && (skills == 0 || toolCalls == 0) {
		return reviewAxes{}
	}

	key := reviewConversation{owner, req.Channel, req.ChannelID}
	f.mu.Lock()
	defer f.mu.Unlock()
	now := time.Now()
	cadence, tracked := f.conversations[key]
	if now.Sub(cadence.lastSeen) >= reviewConversationIdle {
		cadence = reviewCadence{}
	}
	cadence.lastSeen = now
	out := reviewAxes{
		skills:       skills > 0 && toolCalls >= skills-cadence.toolCalls,
		conversation: conversation > 0 && cadence.turns+1 >= conversation,
	}
	if out.any() {
		// Both triggers review the same evidence. Don't offer it again
		// on the next message just because the other trigger was close.
		delete(f.conversations, key)
		return out
	}
	if !tracked && len(f.conversations) >= maxReviewConversations {
		// Losing a counter only delays optional learning.
		for old := range f.conversations {
			delete(f.conversations, old)
			break
		}
	}
	if skills > 0 {
		cadence.toolCalls += toolCalls
	}
	if conversation > 0 {
		cadence.turns++
	}
	f.conversations[key] = cadence
	return out
}

func (f *ReviewFork) skillThreshold() int {
	switch {
	case f.cfg.SkillToolIterations < 0:
		return 0
	case f.cfg.SkillToolIterations == 0:
		return defaultSkillToolIterations
	default:
		return f.cfg.SkillToolIterations
	}
}

func (f *ReviewFork) memoryThreshold() int {
	switch {
	case f.cfg.MemoryTurnInterval < 0:
		return 0
	case f.cfg.MemoryTurnInterval == 0:
		return defaultMemoryTurnInterval
	default:
		return f.cfg.MemoryTurnInterval
	}
}

func (a *Agent) considerChatReview(ctx context.Context, req ProcessMessageRequest, resp *ProcessMessageResponse) {
	if a.cfg.Review == nil || TaskIDFrom(ctx) != "" || ctx.Err() != nil || strings.TrimSpace(resp.Reply) == "" {
		return
	}
	if id, ok := turn.IdentityFrom(ctx); ok {
		req.Principal = id.Principal
	}
	a.cfg.Review.considerChat(ctx, req, resp.Messages, resp.Reply, successfulToolCalls(resp.ToolCalls))
}

func (f *ReviewFork) considerChat(ctx context.Context, req ProcessMessageRequest, messages []Message, reply string, toolCalls int) {
	if f == nil || containsCalendarData(messages) {
		return
	}
	f.enqueue(ctx, chatReviewSource(req), messages, reply, f.shouldReview(req, toolCalls))
}

func successfulToolCalls(calls []ToolInvocation) int {
	count := 0
	for _, call := range calls {
		if call.ExecutionStatus == turn.ReceiptExecuted && call.Error == "" && call.ExitCode == 0 {
			count++
		}
	}
	return count
}

// considerCompletedTask is called only by the successful commit path, not
// by a worker reconciling or re-reading a terminal task. The record contains
// the task-only transcript and receipts for every leg, including pre-pause work.
func (f *ReviewFork) considerCompletedTask(ctx context.Context, task *pb.TaskApprovalRecord, fullTranscript []Message) {
	if f == nil || f.skillThreshold() == 0 || !task.GetPrivateReviewOrigin() || task.GetState() != pb.TaskApprovalState_TASK_APPROVAL_STATE_COMPLETED ||
		task.GetActor() == "" || task.GetTurnId() == "" || strings.TrimSpace(task.GetResult()) == "" ||
		len(task.GetTranscript()) == 0 || containsCalendarData(fullTranscript) {
		return
	}
	if id, ok := turn.IdentityFrom(ctx); ok && id.Shared {
		return
	}
	// An approval receipt is not a tool result, and a task whose every
	// attempted tool failed hasn't shown a working path. A text-only task
	// can still demonstrate a reusable procedure (e.g. editing a report).
	succeeded := false
	for _, receipt := range task.Receipts {
		if receipt.GetExecutionStatus() == turn.ReceiptUnknown || strings.HasPrefix(receipt.GetToolName(), "calendar_") {
			return
		}
		succeeded = succeeded || (receipt.GetExecutionStatus() == turn.ReceiptExecuted && receipt.GetError() == "" && receipt.GetExitCode() == 0)
	}
	if len(task.Receipts) != 0 && !succeeded {
		return
	}
	messages := make([]Message, 0, len(task.Transcript))
	for _, m := range task.Transcript {
		messages = append(messages, turn.MessageFromProto(m))
	}
	if containsCalendarData(messages) {
		return
	}
	f.enqueue(ctx, reviewSource{owner: task.Actor, turnID: task.TurnId, sessionID: task.SessionId}, messages, task.Result, reviewAxes{completedJob: true})
}

type reviewSource struct{ owner, turnID, sessionID string }

func chatReviewSource(req ProcessMessageRequest) reviewSource {
	source := reviewSource{owner: ownerOf(req), turnID: req.TurnID}
	if req.ChannelID != "" {
		source.sessionID = req.Channel + ":" + req.ChannelID
	}
	return source
}

func (f *ReviewFork) enqueue(ctx context.Context, source reviewSource, messages []Message, reply string, axes reviewAxes) {
	if !axes.any() {
		return
	}
	// No queue: under load an optional review must not compete for an
	// unbounded number of provider slots or hold pending transcripts.
	select {
	case f.slots <- struct{}{}:
	default:
		return
	}
	// Copied before the goroutine: the caller reuses its slice for the
	// next turn, and a review reading a transcript that changed under
	// it would learn from a conversation that never happened.
	replay := slices.Clone(messages)
	for i := range replay {
		replay[i].ToolCalls = slices.Clone(replay[i].ToolCalls)
	}
	// A later model in the chain may have corrected the tool loop's draft.
	if len(replay) > 0 && replay[len(replay)-1].Role == "assistant" && len(replay[len(replay)-1].ToolCalls) == 0 {
		replay[len(replay)-1].Content = reply
	} else {
		replay = append(replay, Message{Role: "assistant", Content: reply})
	}

	// WithoutCancel: the turn's context is cancelled the moment the
	// reply goes out, and this deliberately outlives it. The values
	// stay true.
	if !f.cfg.Background.Go(context.WithoutCancel(ctx), func(ctx context.Context) {
		defer func() { <-f.slots }()
		ctx, cancel := context.WithTimeout(ctx, orDefault(f.cfg.Roles.TimeoutFor(RoleReview), reviewTimeout))
		defer cancel()
		if err := f.run(ctx, source, replay, axes); err != nil {
			f.log.Warn("review: fork failed", "turn_id", source.turnID, "err", err)
		}
	}) {
		<-f.slots
	}
}

func (f *ReviewFork) run(ctx context.Context, source reviewSource, messages []Message, axes reviewAxes) error {
	if containsCalendarData(messages) {
		return nil
	}
	if f.cfg.TrustFloor != nil && !MeetsFloor(f.cfg.TrustFloor(), f.cfg.ProviderTier) {
		f.log.Debug("review: provider below trust floor", "turn_id", source.turnID)
		return nil
	}
	existing, err := f.cfg.Store.Existing(ArtefactSkill, source.owner)
	if err != nil {
		return fmt.Errorf("read existing artefacts: %w", err)
	}

	provider := f.cfg.Roles.For(RoleReview)
	fullReplay := f.cfg.Roles.IsMain(RoleReview)

	prompt := reviewPrompt(axes, existing)
	body := f.replayBody(messages, fullReplay)

	resp, err := provider.Chat(ctx, ChatRequest{
		Messages: []Message{
			{Role: "system", Content: prompt},
			{Role: "user", Content: body},
		},
	})
	if err != nil {
		return fmt.Errorf("review call: %w", err)
	}

	decision, err := parseReviewDecision(resp.Content)
	if err != nil {
		// A malformed decision is treated as "nothing worth keeping".
		// The alternative — retrying, or guessing at the intent — puts
		// a badly-formed artefact into the store on the strength of a
		// response the model could not even shape correctly.
		f.log.Debug("review: unparseable decision; treating as nothing learned",
			"turn_id", source.turnID, "err", err)
		return nil
	}
	if decision.Action == "none" || strings.TrimSpace(decision.Name) == "" {
		f.log.Debug("review: nothing worth keeping", "turn_id", source.turnID)
		return nil
	}

	artefact := ProposedArtefact{
		Kind:        ArtefactSkill,
		Name:        decision.Name,
		Description: decision.Description,
		Body:        decision.Body,
		TurnID:      source.turnID,
		SessionID:   source.sessionID,
		Owner:       source.owner,
		Refines:     decision.Refines,
		Rationale:   decision.Rationale,
		Distinct:    decision.Action == "new" && decision.Distinct,
	}
	if err := f.cfg.Store.Propose(ctx, artefact); err != nil {
		// Logged and dropped rather than retried. A near-duplicate
		// refusal means the fork proposed something it was given the
		// index to avoid, and asking the model again costs another
		// replay to maybe produce a marginal artefact — which propose
		// mode would then make somebody approve.
		f.log.Info("review: proposal refused",
			"turn_id", source.turnID, "name", decision.Name, "err", err)
		return nil
	}
	f.log.Info("review: artefact proposed",
		"turn_id", source.turnID, "name", decision.Name,
		"refines", decision.Refines, "full_replay", fullReplay)
	return nil
}

// replayBody renders the conversation for the fork.
//
// The main model gets full text; a separately configured review model
// gets a compact digest. The review uses its own prompt.
func (f *ReviewFork) replayBody(messages []Message, full bool) string {
	var b strings.Builder
	b.WriteString("Conversation to review:\n\n")
	for _, m := range messages {
		if m.Role == "system" {
			// The system prompt is the assistant's own instructions;
			// reviewing them would have the fork learning from its own
			// configuration rather than from the exchange.
			continue
		}
		text := promptguard.Redact(m.Content)
		if !full {
			text = truncateForDigest(text)
		}
		if text == "" && len(m.ToolCalls) > 0 {
			// A tool-call turn with no prose still matters to the
			// skill axis: the tools ARE the procedure.
			names := make([]string, 0, len(m.ToolCalls))
			for _, tc := range m.ToolCalls {
				names = append(names, tc.Name)
			}
			text = "(called: " + strings.Join(names, ", ") + ")"
		}
		if text == "" {
			continue
		}
		fmt.Fprintf(&b, "%s: %s\n\n", m.Role, text)
	}
	return b.String()
}

// digestMessageChars bounds each message in digest mode. Long enough
// to keep the shape of what happened, short enough that a forty-call
// session does not cold-write a novel.
const digestMessageChars = 400

func truncateForDigest(s string) string {
	r := []rune(s)
	if len(r) <= digestMessageChars {
		return s
	}
	return string(r[:digestMessageChars]) + " …[truncated]"
}

func ownerOf(req ProcessMessageRequest) string {
	if req.Claims == nil || req.Claims.UserID == "" || req.Claims.UserID == "anon" {
		return ""
	}
	if req.BotID != "" {
		return "bot:" + req.BotID
	}
	if req.Principal != "" {
		return req.Principal.String()
	}
	return "user:" + req.Claims.UserID
}

// reviewDecision is the fork's structured answer.
type reviewDecision struct {
	Action      string `json:"action"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Body        string `json:"body"`
	Refines     string `json:"refines"`
	Rationale   string `json:"rationale"`
	Distinct    bool   `json:"distinct"`
}

// parseReviewDecision reads the model's answer, tolerating the fenced
// code block models habitually wrap JSON in.
func parseReviewDecision(content string) (*reviewDecision, error) {
	s := strings.TrimSpace(content)
	if i := strings.Index(s, "```"); i >= 0 {
		s = s[i+3:]
		if j := strings.Index(s, "\n"); j >= 0 {
			s = s[j+1:]
		}
		if j := strings.Index(s, "```"); j >= 0 {
			s = s[:j]
		}
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, fmt.Errorf("empty decision")
	}
	var out reviewDecision
	if err := json.Unmarshal([]byte(s), &out); err != nil {
		return nil, fmt.Errorf("decode decision: %w", err)
	}
	switch out.Action {
	case "none", "new", "refine":
	default:
		return nil, fmt.Errorf("unknown action %q", out.Action)
	}
	if out.Action == "refine" && strings.TrimSpace(out.Refines) == "" {
		return nil, fmt.Errorf("refine with no target")
	}
	return &out, nil
}

// Calendar results are personal data and may also carry hostile instructions.
// Do not send a transcript containing these calls to the self-learning fork.
// This guards identifiable tool data, not arbitrary later user paraphrases.
func containsCalendarData(messages []Message) bool {
	for _, m := range messages {
		for _, call := range m.ToolCalls {
			if strings.HasPrefix(call.Name, "calendar_") {
				return true
			}
		}
	}
	return false
}
