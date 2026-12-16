package memory

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"iter"
	"slices"
	"strconv"
	"time"

	bolt "go.etcd.io/bbolt"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/pkg/crypto"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// Bounds on contract 14 review history.
const (
	// MaxReviewHeadsPerPR is how many completed heads the index keeps for one pull request; the oldest go first.
	MaxReviewHeadsPerPR = 32
	// MaxReviewModeHistory is how many mode changes one responsibility keeps; the oldest go first.
	MaxReviewModeHistory = 64
	// MaxReviewRounds bounds the round number a record may carry.
	MaxReviewRounds = 64
)

const (
	// reviewHeadCompleteSlice is the reserved slice ID of the head-complete marker receipt.
	reviewHeadCompleteSlice = "head-complete"
	reviewSequenceKey       = "%020d"
	reviewHashHexSize       = 2 * sha256.Size
	reviewHeadSuffixSize    = 16
	reviewDigitsSize        = 20
	reviewKeySeparator      = '/'
)

// usesReviewHistory reports an entry only contract 14 admits: a post intent, or a receipt carrying a round.
func usesReviewHistory(entry *lobslawv1.LogEntry) bool {
	return entry.GetReviewPostIntent() != nil || entry.GetReviewReceipt().GetRound() != 0
}

// hashReviewFields hashes length-prefixed fields so no two field lists share an input.
func hashReviewFields(fields ...string) string {
	h := sha256.New()
	var lenBuf [binary.MaxVarintLen64]byte
	for _, field := range fields {
		h.Write(binary.AppendUvarint(lenBuf[:0], uint64(len(field))))
		h.Write([]byte(field))
	}
	var sum [sha256.Size]byte
	return hex.EncodeToString(h.Sum(sum[:0]))
}

func reviewHeadPrefix(owner, botID, repository string, pr uint64) string {
	return hashReviewFields(owner, botID, repository, strconv.FormatUint(pr, 10)) + string(reviewKeySeparator)
}

// reviewHeadKey sorts one pull request's entries by completion time, then by a hash of the head, profile and round.
func reviewHeadKey(e *lobslawv1.ReviewHeadEntry) string {
	suffix := hashReviewFields(ReviewKeyOf(e).scope(), strconv.FormatUint(uint64(e.GetRound()), 10))[:reviewHeadSuffixSize]
	return fmt.Sprintf("%s"+reviewSequenceKey+"/%s", reviewHeadPrefix(e.GetOwner(), e.GetBotId(), e.GetRepository(), e.GetPrNumber()), e.GetCompletedAt().AsTime().UnixNano(), suffix)
}

func reviewModePrefix(responsibilityID string) string {
	return responsibilityID + string(reviewKeySeparator)
}

func reviewModeKey(responsibilityID string, sequence uint64) string {
	return fmt.Sprintf("%s"+reviewSequenceKey, reviewModePrefix(responsibilityID), sequence)
}

// ReviewPostKey identifies one post intent: the responsibility, the head and its base, the profile version and the round.
type ReviewPostKey struct {
	ResponsibilityID string
	Repository       string
	PRNumber         uint64
	HeadSHA          string
	BaseSHA          string
	ProfileVersion   string
	Round            uint32
}

// ID is the hash the intent is stored under.
func (k ReviewPostKey) ID() string {
	return hashReviewFields(k.ResponsibilityID, k.Repository, strconv.FormatUint(k.PRNumber, 10), k.HeadSHA, k.BaseSHA, k.ProfileVersion, strconv.FormatUint(uint64(k.Round), 10))
}

func (k ReviewPostKey) validate() error {
	switch {
	case !reviewIDPattern.MatchString(k.ResponsibilityID):
		return reviewInvalid("responsibility id")
	case !reviewRepoPattern.MatchString(k.Repository):
		return reviewInvalid("repository must be lowercase owner/repo")
	case k.PRNumber == 0:
		return reviewInvalid("pull request number")
	case !isLowerHexSHA(k.HeadSHA), !isLowerHexSHA(k.BaseSHA):
		return reviewInvalid("head and base sha must be 40 lowercase hex characters")
	case !plainText(k.ProfileVersion, MaxReviewIdentityBytes):
		return reviewInvalid("profile version")
	case k.Round > MaxReviewRounds:
		return reviewInvalid("round over %d", MaxReviewRounds)
	}
	return nil
}

// ReviewPostKeyOf reads the key fields of a post intent.
func ReviewPostKeyOf(p *lobslawv1.ReviewPostIntent) ReviewPostKey {
	return ReviewPostKey{p.GetResponsibilityId(), p.GetRepository(), p.GetPrNumber(), p.GetHeadSha(), p.GetBaseSha(), p.GetProfileVersion(), p.GetRound()}
}

func reviewPostID(p *lobslawv1.ReviewPostIntent) string { return ReviewPostKeyOf(p).ID() }

// reviewHeadMarker reports a well-formed head-complete marker: COMPLETE with its own recheck and a sorted unique non-empty planned list.
func reviewHeadMarker(r *lobslawv1.ReviewReceipt) bool {
	covered := r.GetCoveredPaths()
	return r.GetSliceId() == reviewHeadCompleteSlice &&
		r.GetStatus() == lobslawv1.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_COMPLETE &&
		validTimestamp(r.GetCreatedAt()) && len(r.GetMissingPaths()) == 0 &&
		r.GetRecheckHeadSha() == r.GetHeadSha() && r.GetRecheckBaseSha() == r.GetBaseSha() &&
		len(covered) > 0 && slices.IsSorted(covered) && len(slices.Compact(slices.Clone(covered))) == len(covered) &&
		!slices.Contains(covered, reviewHeadCompleteSlice)
}

func reviewHeadEntryOf(r *lobslawv1.ReviewReceipt) *lobslawv1.ReviewHeadEntry {
	return &lobslawv1.ReviewHeadEntry{
		Owner: r.Owner, BotId: r.BotId, Repository: r.Repository, PrNumber: r.PrNumber, HeadSha: r.HeadSha, BaseSha: r.BaseSha,
		ProfileSkill: r.ProfileSkill, ProfileVersion: r.ProfileVersion, CompletedAt: r.CreatedAt, Round: r.Round,
	}
}

func validateReviewHeadEntry(e *lobslawv1.ReviewHeadEntry) error {
	if e == nil {
		return reviewInvalid("head entry required")
	}
	if err := ReviewKeyOf(e).validate(); err != nil {
		return err
	}
	switch {
	case !validTimestamp(e.CompletedAt):
		return reviewInvalid("completed time")
	case e.Round > MaxReviewRounds:
		return reviewInvalid("round over %d", MaxReviewRounds)
	}
	return nil
}

func validateReviewModeChange(c *lobslawv1.ReviewModeChange) error {
	switch {
	case c == nil:
		return reviewInvalid("mode change required")
	case !reviewIDPattern.MatchString(c.ResponsibilityId):
		return reviewInvalid("responsibility id")
	case !plainText(c.Owner, MaxReviewIdentityBytes):
		return reviewInvalid("owner")
	case !botIDPattern.MatchString(c.BotId):
		return reviewInvalid("bot id")
	case !validReviewMode(c.From), !validReviewMode(c.To), c.From == c.To:
		return reviewInvalid("a mode change moves between shadow and active")
	case !plainText(c.Actor, MaxReviewIdentityBytes):
		return reviewInvalid("mode change actor")
	case !validTimestamp(c.At):
		return reviewInvalid("mode change time")
	case c.Reason != "" && !plainText(c.Reason, MaxReviewReasonBytes):
		return reviewInvalid("mode change reason")
	case c.Revision == 0:
		return reviewInvalid("mode change revision")
	}
	return nil
}

func validReviewMode(m lobslawv1.ReviewMode) bool {
	return m == lobslawv1.ReviewMode_REVIEW_MODE_SHADOW || m == lobslawv1.ReviewMode_REVIEW_MODE_ACTIVE
}

func validateReviewPostIntentFields(p *lobslawv1.ReviewPostIntent) error {
	if p == nil {
		return reviewInvalid("post intent required")
	}
	if err := ReviewKeyOf(p).validate(); err != nil {
		return err
	}
	if err := ReviewPostKeyOf(p).validate(); err != nil {
		return err
	}
	switch {
	case p.ResponsibilityRevision == 0:
		return reviewInvalid("responsibility revision")
	case !validTimestamp(p.CreatedAt):
		return reviewInvalid("created time")
	}
	return nil
}

// validateNewReviewPostIntent is what a proposal must look like: pending, unposted and with no revision of its own.
func validateNewReviewPostIntent(p *lobslawv1.ReviewPostIntent) error {
	if err := validateReviewPostIntentFields(p); err != nil {
		return err
	}
	if p.State != lobslawv1.ReviewPostState_REVIEW_POST_STATE_PENDING || p.GithubReviewId != 0 || p.PostedAt != nil || p.Revision != 0 {
		return reviewInvalid("a new post intent is pending with no review id, post time or revision")
	}
	return nil
}

// validateStoredReviewPostIntent is what a stored intent must look like in either state.
func validateStoredReviewPostIntent(p *lobslawv1.ReviewPostIntent) error {
	if err := validateReviewPostIntentFields(p); err != nil {
		return err
	}
	if p.Revision == 0 {
		return reviewInvalid("post intent revision")
	}
	switch p.State {
	case lobslawv1.ReviewPostState_REVIEW_POST_STATE_PENDING:
		if p.GithubReviewId != 0 || p.PostedAt != nil {
			return reviewInvalid("a pending post intent has no review id or post time")
		}
	case lobslawv1.ReviewPostState_REVIEW_POST_STATE_POSTED:
		if p.GithubReviewId == 0 || p.GithubReviewId > 1<<63-1 || !validTimestamp(p.PostedAt) {
			return reviewInvalid("a posted intent needs a review id and post time")
		}
	default:
		return reviewInvalid("post state")
	}
	return nil
}

func isDigits(b []byte) bool {
	return !slices.ContainsFunc(b, func(c byte) bool { return c < '0' || c > '9' })
}

func isLowerHex(b []byte) bool {
	return !slices.ContainsFunc(b, func(c byte) bool { return (c < '0' || c > '9') && (c < 'a' || c > 'f') })
}

// validReviewHistoryKey checks a key's shape without opening its value.
func validReviewHistoryKey(bucket string, key []byte) bool {
	switch bucket {
	case BucketReviewPosts:
		return len(key) == reviewHashHexSize && isLowerHex(key)
	case BucketReviewPRHeads:
		want := reviewHashHexSize + 1 + reviewDigitsSize + 1 + reviewHeadSuffixSize
		return len(key) == want && isLowerHex(key[:reviewHashHexSize]) && key[reviewHashHexSize] == reviewKeySeparator &&
			isDigits(key[reviewHashHexSize+1:reviewHashHexSize+1+reviewDigitsSize]) && key[reviewHashHexSize+1+reviewDigitsSize] == reviewKeySeparator &&
			isLowerHex(key[want-reviewHeadSuffixSize:])
	case BucketReviewModeHistory:
		id, seq, ok := bytes.Cut(key, []byte{reviewKeySeparator})
		return ok && reviewIDPattern.Match(id) && len(seq) == reviewDigitsSize && isDigits(seq)
	}
	return false
}

// validateReviewHistoryRecord decodes a stored history value and checks it is well formed and sits under the key its content derives.
func validateReviewHistoryRecord(bucket, key string, plain []byte) error {
	switch bucket {
	case BucketReviewPRHeads:
		var e lobslawv1.ReviewHeadEntry
		if err := proto.Unmarshal(plain, &e); err != nil {
			return err
		}
		if err := validateReviewHeadEntry(&e); err != nil {
			return err
		}
		return keyMatches(key, reviewHeadKey(&e))
	case BucketReviewModeHistory:
		var c lobslawv1.ReviewModeChange
		if err := proto.Unmarshal(plain, &c); err != nil {
			return err
		}
		if err := validateReviewModeChange(&c); err != nil {
			return err
		}
		if c.Sequence == 0 {
			return reviewInvalid("mode change sequence")
		}
		return keyMatches(key, reviewModeKey(c.ResponsibilityId, c.Sequence))
	case BucketReviewPosts:
		var p lobslawv1.ReviewPostIntent
		if err := proto.Unmarshal(plain, &p); err != nil {
			return err
		}
		if err := validateStoredReviewPostIntent(&p); err != nil {
			return err
		}
		return keyMatches(key, reviewPostID(&p))
	}
	return fmt.Errorf("not a review history bucket")
}

func keyMatches(have, want string) error {
	if have != want {
		return errors.New("record does not belong under its key")
	}
	return nil
}

// reviewHistoryActive reads the replicated contract, so every replica gates history at the same log index.
func (f *FSM) reviewHistoryActive() (bool, error) {
	state, err := f.store.ContractState()
	if err != nil {
		return false, err
	}
	return state.Active >= contractReviewHistory, nil
}

// applyReviewReceipt stores a receipt; from contract 14 a well-formed head-complete marker also writes the head index in the same transaction.
func (f *FSM) applyReviewReceipt(entry *lobslawv1.LogEntry, rec *lobslawv1.ReviewReceipt) error {
	key, valid := reviewReceiptKey(rec), validateReviewReceipt(rec)
	if rec.GetSliceId() != reviewHeadCompleteSlice {
		return f.applyReviewCreate(entry, BucketReviewReceipts, key, rec, valid, nil)
	}
	indexed, err := f.reviewHistoryActive()
	if err != nil {
		return err
	}
	if !indexed || !reviewHeadMarker(rec) {
		return f.applyReviewCreate(entry, BucketReviewReceipts, key, rec, valid, nil)
	}
	head := reviewHeadEntryOf(rec)
	return f.applyReviewCreate(entry, BucketReviewReceipts, key, rec, valid, func(b *StoreBatch) error { return putReviewHead(b, head) })
}

// putReviewHead writes one index entry and prunes the pull request's entries to the bound, oldest first.
func putReviewHead(b *StoreBatch, head *lobslawv1.ReviewHeadEntry) error {
	raw, err := proto.Marshal(head)
	if err != nil {
		return fmt.Errorf("marshal %s payload: %w", BucketReviewPRHeads, err)
	}
	if err := b.Put(BucketReviewPRHeads, reviewHeadKey(head), raw); err != nil {
		return err
	}
	prefix := []byte(reviewHeadPrefix(head.Owner, head.BotId, head.Repository, head.PrNumber))
	return pruneReviewPrefix(b.tx.Bucket([]byte(BucketReviewPRHeads)), BucketReviewPRHeads, prefix, MaxReviewHeadsPerPR)
}

// pruneReviewPrefix deletes the oldest keys under prefix beyond limit.
func pruneReviewPrefix(bkt *bolt.Bucket, name string, prefix []byte, limit int) error {
	count := 0
	c := bkt.Cursor()
	for k, _ := c.Seek(prefix); k != nil && bytes.HasPrefix(k, prefix); k, _ = c.Next() {
		count++
	}
	for ; count > limit; count-- {
		k, _ := c.Seek(prefix)
		if err := c.Delete(); err != nil {
			return fmt.Errorf("prune %s/%s: %w", name, k, err)
		}
	}
	return nil
}

// reviewModeChange builds the history entry for a save that changes the mode; nil when no entry is due.
func (f *FSM) reviewModeChange(current, next *lobslawv1.ReviewResponsibility) (*lobslawv1.ReviewModeChange, error) {
	if current == nil || current.Mode == next.Mode {
		return nil, nil
	}
	on, err := f.reviewHistoryActive()
	if err != nil || !on {
		return nil, err
	}
	change := &lobslawv1.ReviewModeChange{
		ResponsibilityId: next.Id, Owner: next.Owner, BotId: next.BotId, From: current.Mode, To: next.Mode,
		Actor: next.ModeChangedBy, At: next.ModeChangedAt, Reason: next.ModeReason, Revision: next.Revision,
	}
	if err := validateReviewModeChange(change); err != nil {
		return nil, err
	}
	return change, nil
}

// appendReviewModeChange gives the entry the next sequence, writes it and prunes the responsibility's history to the bound.
func appendReviewModeChange(b *StoreBatch, change *lobslawv1.ReviewModeChange) error {
	bkt := b.tx.Bucket([]byte(BucketReviewModeHistory))
	if bkt == nil {
		return fmt.Errorf("bucket %q not found", BucketReviewModeHistory)
	}
	prefix := []byte(reviewModePrefix(change.ResponsibilityId))
	sequence, err := nextReviewSequence(bkt, prefix)
	if err != nil {
		return err
	}
	change.Sequence = sequence
	raw, err := proto.Marshal(change)
	if err != nil {
		return fmt.Errorf("marshal %s payload: %w", BucketReviewModeHistory, err)
	}
	if err := b.Put(BucketReviewModeHistory, reviewModeKey(change.ResponsibilityId, sequence), raw); err != nil {
		return err
	}
	return pruneReviewPrefix(bkt, BucketReviewModeHistory, prefix, MaxReviewModeHistory)
}

// lastKeyUnder positions c on the greatest key with prefix, or returns nil when none has it.
func lastKeyUnder(c *bolt.Cursor, prefix []byte) (k, v []byte) {
	upper := bytes.Clone(prefix)
	upper[len(upper)-1]++
	if after, _ := c.Seek(upper); after != nil {
		k, v = c.Prev()
	} else {
		k, v = c.Last()
	}
	if k == nil || !bytes.HasPrefix(k, prefix) {
		return nil, nil
	}
	return k, v
}

// nextReviewSequence is one past the greatest sequence under prefix.
func nextReviewSequence(bkt *bolt.Bucket, prefix []byte) (uint64, error) {
	k, _ := lastKeyUnder(bkt.Cursor(), prefix)
	if k == nil {
		return 1, nil
	}
	last, err := strconv.ParseUint(string(k[len(prefix):]), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%w: review mode history key %q", ErrStorage, k)
	}
	return last + 1, nil
}

// applyReviewPostIntent creates an intent if absent for a live, active responsibility at the intent's revision, or moves a pending one to posted at its expected revision.
func (f *FSM) applyReviewPostIntent(entry *lobslawv1.LogEntry, rec *lobslawv1.ReviewPostIntent) error {
	switch entry.Op {
	case lobslawv1.LogOp_LOG_OP_PUT:
		return f.createReviewPostIntent(entry, rec)
	case lobslawv1.LogOp_LOG_OP_CLAIM:
		return f.markReviewPosted(entry, rec)
	}
	return reviewInvalid("%v is not allowed for a post intent", entry.Op)
}

func (f *FSM) createReviewPostIntent(entry *lobslawv1.LogEntry, rec *lobslawv1.ReviewPostIntent) error {
	if err := validateNewReviewPostIntent(rec); err != nil {
		return err
	}
	id := reviewPostID(rec)
	if err := requireReviewOp(entry, id, lobslawv1.LogOp_LOG_OP_PUT); err != nil {
		return err
	}
	if _, err := f.store.Get(BucketReviewPosts, id); err == nil {
		return nil
	} else if !IsNotFound(err) {
		return err
	}
	current, err := f.currentReviewResponsibility(rec.ResponsibilityId)
	if err != nil {
		return err
	}
	switch {
	case current == nil || current.Owner != rec.Owner || current.BotId != rec.BotId:
		return fmt.Errorf("%w: no live review responsibility %s for this owner and bot", ErrClaimConflict, rec.ResponsibilityId)
	case current.Mode != lobslawv1.ReviewMode_REVIEW_MODE_ACTIVE || current.Revision != rec.ResponsibilityRevision:
		return fmt.Errorf("%w: review responsibility %s is not active at revision %d", ErrClaimConflict, rec.ResponsibilityId, rec.ResponsibilityRevision)
	}
	stored := proto.Clone(rec).(*lobslawv1.ReviewPostIntent)
	stored.Revision = 1
	raw, err := proto.Marshal(stored)
	if err != nil {
		return fmt.Errorf("marshal %s payload: %w", BucketReviewPosts, err)
	}
	return f.put(BucketReviewPosts, id, raw)
}

// markReviewPosted needs no live responsibility: a post that happened is recorded even after a rollback.
func (f *FSM) markReviewPosted(entry *lobslawv1.LogEntry, rec *lobslawv1.ReviewPostIntent) error {
	if entry.ExpectedRevision == nil {
		return fmt.Errorf("%s/%s: expected_revision is required", BucketReviewPosts, entry.Id)
	}
	expected := entry.GetExpectedRevision()
	posted := proto.Clone(rec).(*lobslawv1.ReviewPostIntent)
	posted.Revision = expected + 1
	id := reviewPostID(posted)
	if err := errors.Join(validateStoredReviewPostIntent(posted), requireReviewOp(entry, id, lobslawv1.LogOp_LOG_OP_CLAIM)); err != nil {
		return err
	}
	if posted.State != lobslawv1.ReviewPostState_REVIEW_POST_STATE_POSTED {
		return reviewInvalid("only a posted intent can be recorded")
	}
	raw, err := f.store.Get(BucketReviewPosts, id)
	if err != nil {
		if IsNotFound(err) {
			return fmt.Errorf("%w: review post %s missing", ErrClaimConflict, id)
		}
		return err
	}
	var current lobslawv1.ReviewPostIntent
	if err := proto.Unmarshal(raw, &current); err != nil {
		return fmt.Errorf("decode current review post %s: %w", id, err)
	}
	switch {
	case current.Owner != posted.Owner || current.BotId != posted.BotId || current.ProfileSkill != posted.ProfileSkill ||
		current.ResponsibilityRevision != posted.ResponsibilityRevision || !current.CreatedAt.AsTime().Equal(posted.CreatedAt.AsTime()):
		return fmt.Errorf("%w: review post %s belongs to another owner, bot or record", ErrClaimConflict, id)
	case current.Revision != expected:
		return fmt.Errorf("%w: review post %s stale read, expected revision %d current %d", ErrClaimConflict, id, expected, current.Revision)
	case current.State != lobslawv1.ReviewPostState_REVIEW_POST_STATE_PENDING:
		return fmt.Errorf("%w: review post %s is already recorded as posted", ErrClaimConflict, id)
	}
	next := proto.Clone(&current).(*lobslawv1.ReviewPostIntent)
	next.State, next.GithubReviewId, next.PostedAt, next.Revision = posted.State, posted.GithubReviewId, posted.PostedAt, posted.Revision
	out, err := proto.Marshal(next)
	if err != nil {
		return fmt.Errorf("marshal %s payload: %w", BucketReviewPosts, err)
	}
	return f.put(BucketReviewPosts, id, out)
}

// activateReviewHistory creates the history buckets; entering 14 also backfills the head index and seeds mode history.
func activateReviewHistory(tx *bolt.Tx, cipher *crypto.Cipher, target uint32) error {
	for _, name := range reviewHistoryBuckets {
		if _, err := tx.CreateBucketIfNotExists([]byte(name)); err != nil {
			return err
		}
	}
	if target != contractReviewHistory {
		return nil
	}
	if _, err := backfillReviewHeads(tx, cipher); err != nil {
		return err
	}
	_, err := seedReviewModeHistory(tx, cipher)
	return err
}

// backfillReviewHeads indexes every well-formed head-complete marker already stored and returns how many entries the index holds.
func backfillReviewHeads(tx *bolt.Tx, cipher *crypto.Cipher) (int, error) {
	receipts, heads := tx.Bucket([]byte(BucketReviewReceipts)), tx.Bucket([]byte(BucketReviewPRHeads))
	if receipts == nil || heads == nil {
		return 0, errors.New("review history activation: bucket missing")
	}
	suffix := []byte{reviewKeySeparator}
	suffix = append(suffix, reviewHeadCompleteSlice...)
	var buf []byte
	err := receipts.ForEach(func(k, v []byte) error {
		if !bytes.HasSuffix(k, suffix) {
			return nil
		}
		plain, err := cipher.OpenTo(buf, v)
		if err != nil {
			return fmt.Errorf("backfill %s/%s: %w", BucketReviewReceipts, k, err)
		}
		buf = plain
		var rec lobslawv1.ReviewReceipt
		if err := proto.Unmarshal(plain, &rec); err != nil {
			return fmt.Errorf("backfill %s/%s: %w", BucketReviewReceipts, k, err)
		}
		if reviewReceiptKey(&rec) != string(k) || validateReviewReceipt(&rec) != nil || !reviewHeadMarker(&rec) {
			return nil
		}
		head := reviewHeadEntryOf(&rec)
		raw, err := proto.Marshal(head)
		if err != nil {
			return err
		}
		sealed, err := cipher.Seal(raw)
		if err != nil {
			return err
		}
		return heads.Put([]byte(reviewHeadKey(head)), sealed)
	})
	if err != nil {
		return 0, err
	}
	return pruneAllReviewHeads(heads)
}

// pruneAllReviewHeads applies the per-pull-request bound to a whole index and returns how many entries remain.
func pruneAllReviewHeads(heads *bolt.Bucket) (int, error) {
	var drop, group [][]byte
	var current []byte
	kept := 0
	flush := func() {
		if over := len(group) - MaxReviewHeadsPerPR; over > 0 {
			drop = append(drop, group[:over]...)
		}
		kept += min(len(group), MaxReviewHeadsPerPR)
		group = group[:0]
	}
	err := heads.ForEach(func(k, _ []byte) error {
		prefix := k[:reviewHashHexSize]
		if !bytes.Equal(prefix, current) {
			flush()
			current = bytes.Clone(prefix)
		}
		group = append(group, bytes.Clone(k))
		return nil
	})
	if err != nil {
		return 0, err
	}
	flush()
	for _, k := range drop {
		if err := heads.Delete(k); err != nil {
			return 0, fmt.Errorf("prune %s/%s: %w", BucketReviewPRHeads, k, err)
		}
	}
	return kept, nil
}

// seedReviewModeHistory gives each live responsibility with a recorded mode change one history entry, and returns how many it wrote.
func seedReviewModeHistory(tx *bolt.Tx, cipher *crypto.Cipher) (int, error) {
	live, modes := tx.Bucket([]byte(BucketReviewResponsibilities)), tx.Bucket([]byte(BucketReviewModeHistory))
	if live == nil || modes == nil {
		return 0, errors.New("review history activation: bucket missing")
	}
	seeded := 0
	var buf []byte
	err := live.ForEach(func(k, v []byte) error {
		plain, err := cipher.OpenTo(buf, v)
		if err != nil {
			return fmt.Errorf("seed %s/%s: %w", BucketReviewResponsibilities, k, err)
		}
		buf = plain
		var rec lobslawv1.ReviewResponsibility
		if err := proto.Unmarshal(plain, &rec); err != nil {
			return fmt.Errorf("seed %s/%s: %w", BucketReviewResponsibilities, k, err)
		}
		if rec.ModeChangedAt == nil {
			return nil
		}
		change := &lobslawv1.ReviewModeChange{
			ResponsibilityId: rec.Id, Owner: rec.Owner, BotId: rec.BotId, From: otherReviewMode(rec.Mode), To: rec.Mode,
			Actor: rec.ModeChangedBy, At: rec.ModeChangedAt, Reason: rec.ModeReason, Revision: rec.Revision, Sequence: 1,
		}
		if validateReviewModeChange(change) != nil {
			return nil
		}
		raw, err := proto.Marshal(change)
		if err != nil {
			return err
		}
		sealed, err := cipher.Seal(raw)
		if err != nil {
			return err
		}
		seeded++
		return modes.Put([]byte(reviewModeKey(rec.Id, change.Sequence)), sealed)
	})
	return seeded, err
}

// otherReviewMode is the mode a responsibility moved from: there are only two.
func otherReviewMode(m lobslawv1.ReviewMode) lobslawv1.ReviewMode {
	if m == lobslawv1.ReviewMode_REVIEW_MODE_ACTIVE {
		return lobslawv1.ReviewMode_REVIEW_MODE_SHADOW
	}
	return lobslawv1.ReviewMode_REVIEW_MODE_ACTIVE
}

// historyUnreadable reports whether a failed read is only the history buckets not existing below contract 14.
func (s *ReviewStateStore) historyUnreadable(err error) bool {
	if err == nil {
		return false
	}
	state, stateErr := s.store.ContractState()
	return stateErr == nil && state.Active < contractReviewHistory
}

// newest decodes up to limit records under prefix, newest key first, inside one read transaction, keeping those keep accepts.
func (s *ReviewStateStore) newest[T any, PT interface {
	*T
	proto.Message
}](bucket, prefix string, limit int, keep func(PT) bool) ([]PT, error) {
	var out []PT
	err := s.store.view(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(bucket))
		if b == nil {
			return fmt.Errorf("bucket %q not found", bucket)
		}
		p := []byte(prefix)
		c := b.Cursor()
		var buf []byte
		for k, v := lastKeyUnder(c, p); k != nil && bytes.HasPrefix(k, p) && len(out) < limit; k, v = c.Prev() {
			plain, err := s.store.openStored(buf, v)
			if err != nil {
				return fmt.Errorf("%s/%s: %w", bucket, k, err)
			}
			buf = plain
			rec := PT(new(T))
			if err := proto.Unmarshal(plain, rec); err != nil {
				return fmt.Errorf("review state: decode %s/%s: %w", bucket, k, err)
			}
			if keep(rec) {
				out = append(out, rec)
			}
		}
		return nil
	})
	if s.historyUnreadable(err) {
		return nil, nil
	}
	return out, err
}

// ReviewHistoryActive reports whether the head index and history reads are live at contract 14.
func (s *ReviewStateStore) ReviewHistoryActive() bool {
	if s == nil || s.store == nil {
		return false
	}
	state, err := s.store.ContractState()
	return err == nil && state.Active >= contractReviewHistory
}

// PRHeads yields the completed heads recorded for one pull request, newest first and bounded; below contract 14 it yields none.
func (s *ReviewStateStore) PRHeads(ctx context.Context, owner, botID, repository string, pr uint64) iter.Seq2[*lobslawv1.ReviewHeadEntry, error] {
	switch {
	case ctx.Err() != nil:
		return yieldAll[*lobslawv1.ReviewHeadEntry](nil, ctx.Err())
	case !plainText(owner, MaxReviewIdentityBytes), !botIDPattern.MatchString(botID), !reviewRepoPattern.MatchString(repository), pr == 0:
		return yieldAll[*lobslawv1.ReviewHeadEntry](nil, reviewInvalid("owner, bot, repository and pull request are required"))
	}
	recs, err := s.newest[lobslawv1.ReviewHeadEntry](BucketReviewPRHeads, reviewHeadPrefix(owner, botID, repository, pr), MaxReviewHeadsPerPR, func(e *lobslawv1.ReviewHeadEntry) bool {
		return e.Owner == owner && e.BotId == botID && e.Repository == repository && e.PrNumber == pr
	})
	return yieldAll(recs, err)
}

// ModeHistory yields a responsibility's recorded mode changes, newest first and bounded, bound to its owner and bot.
func (s *ReviewStateStore) ModeHistory(ctx context.Context, owner, botID, responsibilityID string) iter.Seq2[*lobslawv1.ReviewModeChange, error] {
	if _, err := s.GetResponsibility(ctx, owner, botID, responsibilityID); err != nil {
		return yieldAll[*lobslawv1.ReviewModeChange](nil, err)
	}
	recs, err := s.newest[lobslawv1.ReviewModeChange](BucketReviewModeHistory, reviewModePrefix(responsibilityID), MaxReviewModeHistory, func(c *lobslawv1.ReviewModeChange) bool {
		return c.ResponsibilityId == responsibilityID && c.Owner == owner && c.BotId == botID
	})
	return yieldAll(recs, err)
}

// readPostIntent is a point lookup bound to the owner and bot; any other record under the ID is no record.
func (s *ReviewStateStore) readPostIntent(id, owner, botID string) (*lobslawv1.ReviewPostIntent, error) {
	raw, err := s.store.Get(BucketReviewPosts, id)
	if err != nil {
		if IsNotFound(err) || s.historyUnreadable(err) {
			return nil, ErrReviewNotFound
		}
		return nil, err
	}
	rec := new(lobslawv1.ReviewPostIntent)
	if err := proto.Unmarshal(raw, rec); err != nil {
		return nil, fmt.Errorf("review state: decode post intent %s: %w", id, err)
	}
	if rec.Owner != owner || rec.BotId != botID || reviewPostID(rec) != id {
		return nil, ErrReviewNotFound
	}
	return rec, nil
}

// awaitPostIntent polls the local store until the intent satisfies done, since raft exposes no follower apply wait.
func (s *ReviewStateStore) awaitPostIntent(ctx context.Context, id, owner, botID string, done func(*lobslawv1.ReviewPostIntent) bool) (*lobslawv1.ReviewPostIntent, error) {
	ctx, cancel := context.WithTimeout(ctx, reviewReadBackTimeout)
	defer cancel()
	for {
		got, err := s.readPostIntent(id, owner, botID)
		if err == nil && done(got) {
			return got, nil
		}
		if err != nil && !errors.Is(err, ErrReviewNotFound) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("review state: write not visible locally: %w", ctx.Err())
		case <-time.After(reviewReadBackInterval):
		}
	}
}

// PutPostIntent records the intent to post one review for a head; an existing intent is returned unchanged. It needs the responsibility live, active and at the intent's revision.
func (s *ReviewStateStore) PutPostIntent(ctx context.Context, in *lobslawv1.ReviewPostIntent) (*lobslawv1.ReviewPostIntent, error) {
	if err := validateNewReviewPostIntent(in); err != nil {
		return nil, err
	}
	rec := proto.Clone(in).(*lobslawv1.ReviewPostIntent)
	id := reviewPostID(rec)
	if existing, err := s.readPostIntent(id, rec.Owner, rec.BotId); err == nil || !errors.Is(err, ErrReviewNotFound) {
		return existing, err
	}
	if err := s.propose(ctx, &lobslawv1.LogEntry{Op: lobslawv1.LogOp_LOG_OP_PUT, Id: id, Payload: &lobslawv1.LogEntry_ReviewPostIntent{ReviewPostIntent: rec}}); err != nil {
		return nil, err
	}
	return s.awaitPostIntent(ctx, id, rec.Owner, rec.BotId, func(*lobslawv1.ReviewPostIntent) bool { return true })
}

// PostIntent returns the intent for exactly this key and owner, or ErrReviewNotFound.
func (s *ReviewStateStore) PostIntent(ctx context.Context, owner, botID string, key ReviewPostKey) (*lobslawv1.ReviewPostIntent, error) {
	if err := errors.Join(ctx.Err(), key.validate()); err != nil {
		return nil, err
	}
	rec, err := s.readPostIntent(key.ID(), owner, botID)
	if err != nil {
		return nil, err
	}
	if ReviewPostKeyOf(rec) != key {
		return nil, ErrReviewNotFound
	}
	return rec, nil
}

// MarkPosted records the GitHub review ID once, at the intent's current revision; repeating it with the same ID is a no-op.
func (s *ReviewStateStore) MarkPosted(ctx context.Context, owner, botID string, key ReviewPostKey, githubReviewID uint64) (*lobslawv1.ReviewPostIntent, error) {
	current, err := s.PostIntent(ctx, owner, botID, key)
	if err != nil {
		return nil, err
	}
	if current.State == lobslawv1.ReviewPostState_REVIEW_POST_STATE_POSTED {
		if current.GithubReviewId == githubReviewID {
			return current, nil
		}
		return nil, fmt.Errorf("%w: review post %s is already recorded with another review", ErrClaimConflict, key.ID())
	}
	posted := proto.Clone(current).(*lobslawv1.ReviewPostIntent)
	posted.State, posted.GithubReviewId, posted.PostedAt = lobslawv1.ReviewPostState_REVIEW_POST_STATE_POSTED, githubReviewID, timestamppb.New(s.now())
	if err := validateStoredReviewPostIntent(posted); err != nil {
		return nil, err
	}
	expected := current.Revision
	id := key.ID()
	if err := s.propose(ctx, &lobslawv1.LogEntry{Op: lobslawv1.LogOp_LOG_OP_CLAIM, Id: id, ExpectedRevision: &expected, Payload: &lobslawv1.LogEntry_ReviewPostIntent{ReviewPostIntent: posted}}); err != nil {
		return nil, err
	}
	return s.awaitPostIntent(ctx, id, owner, botID, func(p *lobslawv1.ReviewPostIntent) bool {
		return p.State == lobslawv1.ReviewPostState_REVIEW_POST_STATE_POSTED
	})
}
