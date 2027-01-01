package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/atomicfile"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

const (
	chatTurnTTL            = 24 * time.Hour
	chatTurnTimeout        = 15 * time.Minute
	chatTurnMaxRecords     = 128
	chatTurnMaxActive      = 16 // per channel handler, REST, Slack and Telegram alike
	chatTurnMaxOwnerActive = 4
	chatTurnMaxBytes       = 512 << 10
	chatTurnPayloadLimit   = chatTurnMaxBytes - 4096
)

// turnCapacityReply is what a channel tells a user whose turn arrived past chatTurnMaxActive.
const turnCapacityReply = "I'm working on too many conversations right now. Send that again in a minute."

type chatTurnRequest struct {
	ID        string                 `json:"id"`
	Bot       string                 `json:"bot,omitempty"`
	SessionID string                 `json:"session_id,omitempty"`
	Message   string                 `json:"message"`
	UploadIDs []string               `json:"upload_ids,omitempty"`
	Report    *types.ReportReference `json:"report,omitempty"`
	// Job is a Hearth job of this hob that the message is about.
	Job string `json:"job,omitempty"`
}

type chatFile struct {
	Name        string `json:"name"`
	MIME        string `json:"mime"`
	Size        int    `json:"size"`
	PreviewJPEG []byte `json:"preview_jpeg,omitempty"`
}

func sameChatRequest(a, b chatTurnRequest) bool {
	return a.ID == b.ID && a.Bot == b.Bot && a.SessionID == b.SessionID && a.Message == b.Message && slices.Equal(a.UploadIDs, b.UploadIDs) && a.Report.Equal(b.Report) && a.Job == b.Job
}

type chatTurn struct {
	chatTurnRequest
	Owner     string          `json:"-"`
	State     string          `json:"state"`
	Event     string          `json:"event,omitempty"`
	Data      json.RawMessage `json:"data,omitempty"`
	Order     uint64          `json:"order,omitempty"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
	Files     []chatFile      `json:"files,omitempty"`
	cancel    context.CancelFunc

	CheckpointAvailable   bool `json:"checkpoint_available,omitempty"`
	CheckpointUncertain   bool `json:"checkpoint_uncertain,omitempty"`
	checkpoint            []byte
	isCheckpointUncertain bool
	// historySeq is the newest stored message the turn started from, so a resume can tell
	// whether the shared transcript moved on even when the checkpoint's own view was trimmed.
	historySeq uint64
	// resuming and overtaken track a claimed resume, so a fresh turn in its conversation
	// stops it without per-conversation state that outlives the journal's records.
	resuming, overtaken bool
}

type savedChatTurn struct {
	Version             int
	Owner               string
	Turn                *chatTurn
	Checkpoint          []byte `json:",omitempty"`
	CheckpointUncertain bool   `json:",omitempty"`
	HistorySeq          uint64 `json:",omitempty"`
}

// The gateway keeps a bounded, encrypted reconnect journal beside its login
// store. It is node-local, not a work queue: interrupted execution is never replayed.
type chatTurns struct {
	mu           sync.Mutex
	entries      map[string]*chatTurn
	lastOrder    uint64
	dir          string
	cipher       *crypto.Cipher
	ctx          context.Context
	closed       bool
	wg           sync.WaitGroup
	log          *slog.Logger
	retirePrompt func(context.Context, string, string) error
	// logOversizedCheckpoint makes the oversized-checkpoint warning fire once
	// per journal, not once per oversized checkpoint.
	logOversizedCheckpoint sync.Once
}

func newChatTurns() *chatTurns {
	return &chatTurns{entries: make(map[string]*chatTurn), ctx: context.Background(), log: slog.Default()}
}
func chatTurnKey(owner, id string) string {
	sum := sha256.Sum256([]byte(owner + "\x00" + id))
	return hex.EncodeToString(sum[:])
}
func activeChatTurn(state string) bool { return state == "running" || state == "waiting" }

func (t *chatTurns) open(ctx context.Context, loginPath string) error {
	t.ctx = ctx
	if loginPath == "" {
		return nil
	}
	t.dir = filepath.Join(filepath.Dir(loginPath), "chat-turns")
	if err := os.MkdirAll(t.dir, 0o700); err != nil {
		return err
	}
	keyPath := filepath.Join(t.dir, "journal.key")
	raw, err := os.ReadFile(keyPath)
	if os.IsNotExist(err) {
		key, keyErr := crypto.GenerateKey()
		if keyErr != nil {
			return keyErr
		}
		raw = key[:]
		if err = atomicfile.WritePrivate(keyPath, raw); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if len(raw) != crypto.KeySize {
		return errors.New("invalid chat journal key")
	}
	t.cipher, err = crypto.NewCipher(crypto.Key(raw))
	if err != nil {
		return err
	}
	files, err := os.ReadDir(t.dir)
	if err != nil {
		return err
	}
	for _, file := range files {
		if filepath.Ext(file.Name()) != ".turn" {
			continue
		}
		turn, err := t.readRecord(file)
		if err != nil {
			t.quarantine(file.Name(), err)
			continue
		}
		t.lastOrder = max(t.lastOrder, turn.Order)
		if turn.State == "waiting" && t.retirePrompt != nil {
			var prompt pb.ConsoleConfirmation
			// One stuck approval must not keep the gateway down; the prompt's own expiry retires it.
			if err := protojson.Unmarshal(turn.Data, &prompt); err != nil {
				t.log.Warn("chat journal: decode interrupted approval", "record", file.Name(), "err", err)
			} else if prompt.PromptId != "" {
				if err := t.retirePrompt(ctx, turn.Owner, prompt.PromptId); err != nil {
					t.log.Warn("chat journal: retire interrupted approval", "record", file.Name(), "prompt_id", prompt.PromptId, "err", err)
				}
			}
		}
		if time.Since(turn.CreatedAt) >= chatTurnTTL {
			if err := os.Remove(filepath.Join(t.dir, file.Name())); err != nil {
				t.log.Warn("chat journal expired record could not be removed", "record", file.Name(), "err", err)
			}
			continue
		}
		if len(t.entries) >= chatTurnMaxRecords {
			t.log.Warn("chat journal capacity reached; skipping record", "record", file.Name())
			continue
		}
		if activeChatTurn(turn.State) {
			message := "The gateway restarted before this reply finished. Review the conversation before sending again; actions may already have run."
			if turn.State == "waiting" {
				message = approvalCancelledReply
			}
			turn.State, turn.Event = "interrupted", "error"
			turn.Data = chatErrorData(message)
			turn.UpdatedAt = time.Now().UTC()
			if err := t.save(turn); err != nil {
				t.log.Warn("chat journal interruption could not be retained", "record", file.Name(), "err", err)
			}
		}
		t.entries[chatTurnKey(turn.Owner, turn.ID)] = turn
	}
	return nil
}

func (t *chatTurns) readRecord(file os.DirEntry) (*chatTurn, error) {
	info, err := file.Info()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > chatTurnMaxBytes+chatPreviewRecordBytes+chatCheckpointRecordBytes+128 {
		return nil, errors.New("chat journal record is not a bounded regular file")
	}
	sealed, err := os.ReadFile(filepath.Join(t.dir, file.Name()))
	if err != nil {
		return nil, err
	}
	plain, err := t.cipher.OpenTo(nil, sealed)
	if err != nil {
		return nil, fmt.Errorf("decrypt chat journal: %w", err)
	}
	var record savedChatTurn
	if err := json.Unmarshal(plain, &record); err != nil {
		return nil, errors.New("invalid chat journal JSON")
	}
	if record.Version != 1 || record.Turn == nil || record.Owner == "" || file.Name() != chatTurnKey(record.Owner, record.Turn.ID)+".turn" {
		return nil, errors.New("invalid chat journal record")
	}
	record.Turn.Owner = record.Owner
	if len(record.Checkpoint) > chatCheckpointMaxBytes {
		return nil, errors.New("chat checkpoint exceeds retention limit")
	}
	record.Turn.checkpoint = record.Checkpoint
	record.Turn.historySeq = record.HistorySeq
	record.Turn.isCheckpointUncertain = record.CheckpointUncertain
	return record.Turn, nil
}

// A reconnect cache is not a startup prerequisite. Preserve unreadable bytes
// for inspection, using an exclusively reserved name so earlier quarantines
// cannot be overwritten. A filesystem failure to quarantine still skips it.
func (t *chatTurns) quarantine(name string, cause error) {
	t.log.Warn("chat journal record unreadable; skipping", "record", name, "err", cause)
	file, err := os.CreateTemp(t.dir, name+".unreadable-*")
	if err != nil {
		t.log.Warn("chat journal record could not be quarantined", "record", name, "err", err)
		return
	}
	target := file.Name()
	err = file.Close()
	if err == nil {
		err = os.Rename(filepath.Join(t.dir, name), target)
	}
	if err != nil {
		_ = os.Remove(target)
		t.log.Warn("chat journal record could not be quarantined", "record", name, "err", err)
	}
}

func chatErrorData(message string) json.RawMessage {
	data, _ := json.Marshal(map[string]string{"message": message})
	return data
}

var errChatReplyTooLarge = errors.New("reply exceeds retention limit; inspect recorded conversation")

// encode applies both retention limits, encoding the record once, as write stores it.
func (t *chatTurns) encode(turn *chatTurn) ([]byte, error) {
	if len(turn.Data)+len(turn.Message) > chatTurnPayloadLimit {
		return nil, errChatReplyTooLarge
	}
	if t.dir == "" {
		return nil, nil
	}
	return encodeChatTurn(turn)
}

func encodeChatTurn(turn *chatTurn) ([]byte, error) {
	raw, err := json.Marshal(savedChatTurn{Version: 1, Owner: turn.Owner, Turn: turn, HistorySeq: turn.historySeq})
	if err == nil && len(raw) > chatTurnMaxBytes+chatPreviewRecordBytes {
		return nil, errors.New("chat turn exceeds retention limit")
	}
	if err != nil || len(turn.checkpoint) == 0 {
		return raw, err
	}
	return json.Marshal(savedChatTurn{Version: 1, Owner: turn.Owner, Turn: turn, Checkpoint: turn.checkpoint, CheckpointUncertain: turn.isCheckpointUncertain, HistorySeq: turn.historySeq})
}

// withoutContextUsage drops the optional meter from a reply. It re-encodes with
// protojson, as the reply was written, so the remaining text keeps its escaping.
func withoutContextUsage(event string, data json.RawMessage) (json.RawMessage, bool) {
	var reply proto.Message
	switch event {
	case "final":
		reply = &pb.ConsoleReply{}
	case "reply":
		reply = &pb.ConsoleBotReply{}
	default:
		return data, false
	}
	if protojson.Unmarshal(data, reply) != nil {
		return data, false
	}
	message := reply.ProtoReflect()
	field := message.Descriptor().Fields().ByName("context_usage")
	if field == nil || !message.Has(field) {
		return data, false
	}
	message.Clear(field)
	stripped, err := protojson.Marshal(reply)
	if err != nil || len(stripped) >= len(data) {
		return data, false
	}
	return stripped, true
}

type chatDiscovery struct {
	Turn           *chatTurn       `json:"turn"`
	ReplyID        string          `json:"reply_turn_id,omitempty"`
	ReplyDurableID string          `json:"reply_durable_turn_id,omitempty"`
	ReplyUsage     json.RawMessage `json:"reply_context_usage,omitempty"`
}

func newerChatTurn(turn, latest *chatTurn) bool {
	if latest == nil || turn.Order != latest.Order {
		return latest == nil || turn.Order > latest.Order
	}
	// Journals written before admission order was recorded use wall time.
	if !turn.CreatedAt.Equal(latest.CreatedAt) {
		return turn.CreatedAt.After(latest.CreatedAt)
	}
	return turn.ID > latest.ID
}

// Discover the attempt and the newest visible reply from the same journal state.
func (t *chatTurns) discover(owner, bot, session string) chatDiscovery {
	t.mu.Lock()
	defer t.mu.Unlock()
	var latest, reply *chatTurn
	var result chatDiscovery
	for _, turn := range t.entries {
		if turn.Owner != owner || turn.Bot != bot || turn.SessionID != session || time.Since(turn.CreatedAt) >= chatTurnTTL {
			continue
		}
		if newerChatTurn(turn, latest) {
			latest = turn
		}
		if turn.State == "completed" && (turn.Event == "reply" || turn.Event == "final") && newerChatTurn(turn, reply) {
			var body struct {
				Text, Reply  string
				TurnID       string          `json:"turnId"`
				ContextUsage json.RawMessage `json:"contextUsage"`
			}
			if json.Unmarshal(turn.Data, &body) == nil && strings.TrimSpace(body.Text+body.Reply) != "" {
				reply = turn
				result.ReplyID, result.ReplyDurableID, result.ReplyUsage = turn.ID, body.TurnID, body.ContextUsage
			}
		}
	}
	if latest != nil {
		result.Turn = copyChatTurn(latest)
	}
	return result
}

func (t *chatTurns) save(turn *chatTurn) error {
	if t.dir == "" {
		return nil
	}
	raw, err := encodeChatTurn(turn)
	if err != nil {
		return err
	}
	return t.write(turn, raw)
}

// checkpoint shares the encrypted record so completion and retention remove private state too.
func (t *chatTurns) checkpoint(owner, id string, continuation *pb.Continuation) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	turn := t.entries[chatTurnKey(owner, id)]
	// Once the journal is shutting down the saved checkpoint is final: refusing
	// here stops the run before it marks it uncertain or writes a fallback reply.
	if turn == nil || !activeChatTurn(turn.State) || t.closed || (t.ctx != nil && t.ctx.Err() != nil) {
		return errors.New("chat checkpoint no longer active")
	}
	next := *turn
	if continuation == nil {
		if len(next.checkpoint) == 0 || next.isCheckpointUncertain {
			return nil
		}
		next.isCheckpointUncertain = true
	} else {
		if proto.Size(continuation) > chatCheckpointMaxBytes {
			// An oversized checkpoint is dropped, not fatal: the turn keeps running
			// and simply cannot be resumed from it. Log once per journal.
			t.logOversizedCheckpoint.Do(func() {
				t.log.Warn("chat checkpoint exceeds retention limit; dropped, turn is not resumable",
					"turn", id, "bytes", proto.Size(continuation))
			})
			next.checkpoint, next.isCheckpointUncertain = nil, false
		} else {
			raw, err := proto.Marshal(continuation)
			if err != nil {
				return fmt.Errorf("encode chat checkpoint: %w", err)
			}
			next.checkpoint, next.isCheckpointUncertain = raw, false
		}
	}
	if err := t.save(&next); err != nil {
		return fmt.Errorf("save chat checkpoint: %w", err)
	}
	*turn = next
	return nil
}

// The three resume refusals; the REST handler maps each to a fixed client message.
var (
	errChatNotInterrupted      = errors.New("chat turn is not interrupted")
	errChatNoCheckpoint        = errors.New("chat turn has no checkpoint")
	errChatUncertainCheckpoint = errors.New("chat turn checkpoint is uncertain")
	errChatResumeExpired       = errors.New("chat turn is too old to resume")
)

// claimResume consumes an interrupted turn's checkpoint and marks the turn running again.
// The claim consumes the checkpoint under the lock, so a second claim is always refused.
// A successful claim arms the turn with the resuming run's cancel func and counts it, so
// Stop and shutdown can reach it; the caller must balance that count if it never runs.
func (t *chatTurns) claimResume(owner, id string, cancel context.CancelFunc) (*chatTurn, []byte, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	turn := t.entries[chatTurnKey(owner, id)]
	if turn == nil {
		return nil, nil, errors.New("chat turn no longer exists")
	}
	switch {
	case turn.State != "interrupted":
		return nil, nil, errChatNotInterrupted
	case len(turn.checkpoint) == 0:
		return nil, nil, errChatNoCheckpoint
	case turn.isCheckpointUncertain:
		return nil, nil, errChatUncertainCheckpoint
	case time.Since(turn.CreatedAt) > chatTurnTTL-chatTurnTimeout:
		// A resumed run must finish before the record expires, or it would run unseen.
		return nil, nil, errChatResumeExpired
	}
	if err := t.admitLocked(owner, turn.chatTurnRequest); err != nil {
		return nil, nil, err
	}
	next := *turn
	checkpoint := next.checkpoint
	next.checkpoint, next.isCheckpointUncertain, next.State = nil, false, "running"
	next.resuming, next.overtaken = true, false
	next.UpdatedAt = time.Now().UTC()
	if err := t.save(&next); err != nil {
		return nil, nil, fmt.Errorf("save chat checkpoint claim: %w", err)
	}
	next.cancel = cancel
	*turn = next
	t.wg.Add(1)
	return copyChatTurn(turn), checkpoint, nil
}

func (t *chatTurns) write(turn *chatTurn, raw []byte) error {
	if t.dir == "" {
		return nil
	}
	sealed, err := t.cipher.Seal(raw)
	if err != nil {
		return err
	}
	return atomicfile.WritePrivate(filepath.Join(t.dir, chatTurnKey(turn.Owner, turn.ID)+".turn"), sealed)
}

// discard removes a record whose latest state could not be saved, so a restart cannot bring
// back an older copy that still offers its checkpoint.
func (t *chatTurns) discard(turn *chatTurn) {
	if t.dir == "" {
		return
	}
	if err := os.Remove(filepath.Join(t.dir, chatTurnKey(turn.Owner, turn.ID)+".turn")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.log.Warn("chat journal: cannot remove a record that failed to save", "err", err)
	}
}

func copyChatTurn(turn *chatTurn) *chatTurn {
	copy := *turn
	copy.CheckpointAvailable = turn.State == "interrupted" && len(turn.checkpoint) > 0
	copy.CheckpointUncertain = copy.CheckpointAvailable && turn.isCheckpointUncertain
	copy.checkpoint = nil
	copy.Data = append(json.RawMessage(nil), turn.Data...)
	copy.UploadIDs = append([]string(nil), turn.UploadIDs...)
	copy.Files = append([]chatFile(nil), turn.Files...)
	copy.cancel = nil
	return &copy
}

func (t *chatTurns) get(owner, id string) *chatTurn {
	t.mu.Lock()
	defer t.mu.Unlock()
	turn := t.entries[chatTurnKey(owner, id)]
	if turn == nil || time.Since(turn.CreatedAt) >= chatTurnTTL {
		return nil
	}
	return copyChatTurn(turn)
}

// Create is idempotent before execution starts, including after a lost HTTP response.
var (
	errChatConversationBusy = errors.New("a reply is already running for this conversation")
	errChatCapacity         = errors.New("chat turn capacity reached; retry later")
)

// admitLocked applies the running-turn limits shared by new and resumed turns.
func (t *chatTurns) admitLocked(owner string, request chatTurnRequest) error {
	active, own := 0, 0
	for _, turn := range t.entries {
		if !activeChatTurn(turn.State) {
			continue
		}
		active++
		if turn.Owner == owner {
			own++
			if turn.Bot == request.Bot && turn.SessionID == request.SessionID {
				return errChatConversationBusy
			}
		}
	}
	if t.closed || active >= chatTurnMaxActive || own >= chatTurnMaxOwnerActive {
		return errChatCapacity
	}
	return nil
}

func (t *chatTurns) create(owner string, request chatTurnRequest, cancel context.CancelFunc, files ...chatFile) (*chatTurn, bool, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	key := chatTurnKey(owner, request.ID)
	if old := t.entries[key]; old != nil {
		if !sameChatRequest(old.chatTurnRequest, request) {
			return nil, false, errors.New("request id already used for a different message")
		}
		return copyChatTurn(old), false, nil
	}
	for key, turn := range t.entries {
		if !activeChatTurn(turn.State) && time.Since(turn.CreatedAt) >= chatTurnTTL {
			if t.dir != "" {
				if err := os.Remove(filepath.Join(t.dir, key+".turn")); err != nil {
					return nil, false, err
				}
			}
			delete(t.entries, key)
		}
	}
	if err := t.admitLocked(owner, request); err != nil {
		return nil, false, err
	}
	if len(t.entries) >= chatTurnMaxRecords {
		return nil, false, errChatCapacity
	}
	now := time.Now().UTC()
	if err := t.supersedeLocked(owner, request.Bot, request.SessionID, now); err != nil {
		return nil, false, err
	}
	// A persisted order survives ties and wall-clock adjustments. The time
	// floor also gives a fresh journal an order after previously expired records.
	order := max(t.lastOrder+1, uint64(now.UnixMicro()))
	turn := &chatTurn{chatTurnRequest: request, Owner: owner, State: "running", Order: order, CreatedAt: now, UpdatedAt: now, cancel: cancel}
	turn.Files = files
	if err := t.save(turn); err != nil {
		return nil, false, err
	}
	t.lastOrder = order
	t.entries[key] = turn
	t.wg.Add(1)
	return copyChatTurn(turn), true, nil
}

func (t *chatTurns) event(owner, id, event string, data json.RawMessage) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	turn := t.entries[chatTurnKey(owner, id)]
	if turn == nil || !activeChatTurn(turn.State) {
		return nil
	}
	next := *turn
	next.Event, next.Data, next.UpdatedAt = event, data, time.Now().UTC()
	switch event {
	case "started":
		next.State = "running"
	case "needs_confirmation":
		next.State = "waiting"
	case "reply", "final", "accepted":
		next.State = "completed"
		next.checkpoint, next.isCheckpointUncertain = nil, false
	case "error":
		// A failed turn never resumes, so its private checkpoint goes too.
		next.State = "failed"
		next.checkpoint, next.isCheckpointUncertain = nil, false
	case "interrupted":
		next.State, next.Event = "interrupted", "error"
	case "working", "typing", "interim", "queued":
		// Preserve the pending confirmation across heartbeat ticks.
		// Interim counts too: it fires 30 s in, while the prompt may still be being read.
		if turn.State == "waiting" {
			return nil
		}
		// A queued turn stays queued through heartbeats; "started" or real output ends the wait.
		if turn.Event == "queued" && (event == "working" || event == "typing" || event == "interim") {
			return nil
		}
		// Heartbeats stay in memory: recovery never reads them.
		*turn = next
		return nil
	}
	raw, err := t.encode(&next)
	if err != nil {
		// The reply matters more than its optional context meter.
		if stripped, ok := withoutContextUsage(event, next.Data); ok {
			next.Data = stripped
			raw, err = t.encode(&next)
		}
	}
	if errors.Is(err, errChatReplyTooLarge) {
		return err
	}
	if err == nil {
		err = t.write(&next, raw)
	}
	if err != nil {
		// The worker cannot make this result durable. Release the in-memory
		// conversation rather than leaving it running until Stop or restart.
		turn.State, turn.Event = "interrupted", "error"
		// The run may have finished, so its checkpoint can no longer be resumed safely.
		turn.checkpoint, turn.isCheckpointUncertain = nil, false
		turn.Data = chatErrorData("Cannot retain the reply. Inspect the recorded conversation before sending again.")
		turn.UpdatedAt = next.UpdatedAt
		t.discard(turn)
		return err
	}
	*turn = next
	return nil
}

func (t *chatTurns) stop(owner, id string) *chatTurn {
	t.mu.Lock()
	defer t.mu.Unlock()
	turn := t.entries[chatTurnKey(owner, id)]
	if turn == nil {
		return nil
	}
	if activeChatTurn(turn.State) {
		turn.State, turn.Event, turn.Data = "cancelled", "error", chatErrorData("Response stopped. Any actions already performed are not undone.")
		turn.checkpoint, turn.isCheckpointUncertain = nil, false
		turn.UpdatedAt = time.Now().UTC()
		if err := t.save(turn); err != nil {
			turn.State = "interrupted"
			t.discard(turn)
		}
		if turn.cancel != nil {
			turn.cancel()
		}
	}
	return copyChatTurn(turn)
}

// noteHistory records the newest stored message a running turn started from.
func (t *chatTurns) noteHistory(owner, id string, seq uint64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if turn := t.entries[chatTurnKey(owner, id)]; turn != nil && activeChatTurn(turn.State) {
		turn.historySeq = seq
	}
}

// forget drops a conversation's finished turns, so a reload after New chat
// does not bring the last exchange back. A running turn holds the lease
// the reset waits for, so none is active here; any that is stays.
func (t *chatTurns) forget(owner, bot, session string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for key, turn := range t.entries {
		if turn.Owner != owner || turn.Bot != bot || turn.SessionID != session || activeChatTurn(turn.State) {
			continue
		}
		delete(t.entries, key)
		t.discard(turn)
	}
}

// supersede retires the checkpoints of interrupted turns in a conversation that has moved on:
// a resume would continue a transcript that no longer ends where the checkpoint does.
func (t *chatTurns) supersede(owner, bot, session string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.supersedeLocked(owner, bot, session, time.Now().UTC())
}

func (t *chatTurns) supersedeLocked(owner, bot, session string, now time.Time) error {
	for _, stale := range t.entries {
		if stale.Owner != owner || stale.Bot != bot || stale.SessionID != session {
			continue
		}
		if stale.resuming && activeChatTurn(stale.State) {
			stale.overtaken = true
			continue
		}
		if stale.State != "interrupted" {
			continue
		}
		if len(stale.checkpoint) == 0 && !stale.isCheckpointUncertain {
			continue
		}
		next := *stale
		next.checkpoint, next.isCheckpointUncertain = nil, false
		next.UpdatedAt = now
		if err := t.save(&next); err != nil {
			return err
		}
		*stale = next
	}
	return nil
}

// movedOn reports whether a fresh turn started in the conversation since this resume was
// claimed: the resumed run would then continue a transcript that no longer ends there.
func (t *chatTurns) movedOn(owner, id string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	turn := t.entries[chatTurnKey(owner, id)]
	return turn != nil && turn.overtaken
}

// isClosed reports whether the journal is shutting down, which interrupts every running turn.
func (t *chatTurns) isClosed() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.closed || (t.ctx != nil && t.ctx.Err() != nil)
}

func (t *chatTurns) close() {
	t.mu.Lock()
	t.closed = true
	for _, turn := range t.entries {
		if activeChatTurn(turn.State) && turn.cancel != nil {
			turn.cancel()
		}
	}
	t.mu.Unlock()
	done := make(chan struct{})
	go func() { t.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(restShutdownTimeout):
	}
}
