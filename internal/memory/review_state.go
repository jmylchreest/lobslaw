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
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	bolt "go.etcd.io/bbolt"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// Bounds on review state, shared by the pre-proposal checks and the FSM.
const (
	// MaxReviewDecisionsPerResponsibility is how many newest decisions one responsibility keeps.
	MaxReviewDecisionsPerResponsibility = 200
	// MaxReviewResponsibilities caps stored responsibilities cluster-wide.
	MaxReviewResponsibilities = 1024
	// MaxReviewResponsibilitiesPerOwner caps stored responsibilities for one owner.
	MaxReviewResponsibilitiesPerOwner = 64
	// MaxReviewRetiredPerOwner caps the IDs one owner may ever retire from contract 12; past it no new responsibility is created.
	MaxReviewRetiredPerOwner = 1024
	// MaxReviewRepositories caps repositories on one responsibility.
	MaxReviewRepositories = 64
	// MaxReviewListEntries caps short lists such as authors, checks and perspectives.
	MaxReviewListEntries = 64
	// MaxReviewPaths caps paths on one receipt.
	MaxReviewPaths = 4096
	// MaxReviewCallIDs caps trusted tool receipt IDs on one receipt.
	MaxReviewCallIDs = 512
	// MaxReviewReasons caps hold, release and unknown reasons on one decision.
	MaxReviewReasons = 32
	// MaxReviewIdentityBytes caps owner, skill, version and task identifiers.
	MaxReviewIdentityBytes = 256
	// MaxReviewShortBytes caps names such as perspectives, reasons, authors and checks.
	MaxReviewShortBytes = 128
	// MaxReviewPathBytes caps one repository path.
	MaxReviewPathBytes = 1024
	// MaxReviewReasonBytes caps a recorded mode-change reason.
	MaxReviewReasonBytes = 512
	// MaxReviewDuration caps quiet and follow-up periods.
	MaxReviewDuration = 30 * 24 * time.Hour
)

const (
	reviewSHALength        = 40
	reviewApplyTimeout     = 5 * time.Second
	reviewReadBackTimeout  = 5 * time.Second
	reviewReadBackInterval = 20 * time.Millisecond
	reviewDecisionTimeKey  = "%020d"
	reviewDecisionHashSize = 8
)

var (
	// ErrReviewNotFound is returned for a missing record and for one whose key fields differ.
	ErrReviewNotFound = errors.New("review state: not found")
	// ErrReviewInvalid marks a record that fails validation; a forwarded rejection keeps this meaning on the follower.
	ErrReviewInvalid error = reviewInvalidError{}

	reviewRepoPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,99}/[a-z0-9._-]{1,100}$`)
	reviewIDPattern   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
)

type reviewInvalidError struct{}

func (reviewInvalidError) Error() string { return "review state: invalid record" }

func (reviewInvalidError) GRPCStatus() *status.Status {
	return status.New(codes.InvalidArgument, "review state: invalid record")
}

// ReviewKey is the identity every observation, receipt and decision is bound to.
type ReviewKey struct {
	Owner          string
	BotID          string
	Repository     string
	PRNumber       uint64
	HeadSHA        string
	BaseSHA        string
	ProfileSkill   string
	ProfileVersion string
}

type reviewKeyed interface {
	GetOwner() string
	GetBotId() string
	GetRepository() string
	GetPrNumber() uint64
	GetHeadSha() string
	GetBaseSha() string
	GetProfileSkill() string
	GetProfileVersion() string
}

type reviewRecord interface {
	proto.Message
	reviewKeyed
}

// ReviewKeyOf reads the key fields of an observation, receipt or decision.
func ReviewKeyOf(m reviewKeyed) ReviewKey {
	return ReviewKey{m.GetOwner(), m.GetBotId(), m.GetRepository(), m.GetPrNumber(), m.GetHeadSha(), m.GetBaseSha(), m.GetProfileSkill(), m.GetProfileVersion()}
}

func reviewInvalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrReviewInvalid, fmt.Sprintf(format, args...))
}

func plainText(s string, limit int) bool {
	if s == "" || len(s) > limit || !utf8.ValidString(s) {
		return false
	}
	return !strings.ContainsFunc(s, unicode.IsControl)
}

func isLowerHexSHA(s string) bool {
	if len(s) != reviewSHALength {
		return false
	}
	for i := range len(s) {
		if c := s[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func (k ReviewKey) validate() error {
	switch {
	case !plainText(k.Owner, MaxReviewIdentityBytes):
		return reviewInvalid("owner")
	case !botIDPattern.MatchString(k.BotID):
		return reviewInvalid("bot id")
	case !reviewRepoPattern.MatchString(k.Repository):
		return reviewInvalid("repository must be lowercase owner/repo")
	case k.PRNumber == 0:
		return reviewInvalid("pull request number")
	case !isLowerHexSHA(k.HeadSHA):
		return reviewInvalid("head sha must be 40 lowercase hex characters")
	case !isLowerHexSHA(k.BaseSHA):
		return reviewInvalid("base sha must be 40 lowercase hex characters")
	case !plainText(k.ProfileSkill, MaxReviewIdentityBytes):
		return reviewInvalid("profile skill")
	case !plainText(k.ProfileVersion, MaxReviewIdentityBytes):
		return reviewInvalid("profile version")
	}
	return nil
}

func (k ReviewKey) scope() string {
	h := sha256.New()
	var lenBuf [binary.MaxVarintLen64]byte
	for _, field := range [...]string{k.Owner, k.BotID, k.Repository, strconv.FormatUint(k.PRNumber, 10), k.HeadSHA, k.BaseSHA, k.ProfileSkill, k.ProfileVersion} {
		h.Write(binary.AppendUvarint(lenBuf[:0], uint64(len(field))))
		h.Write([]byte(field))
	}
	var sum [sha256.Size]byte
	return hex.EncodeToString(h.Sum(sum[:0]))
}

// ReviewReportTurnID binds a Hearth delivery to a responsibility and its complete sorted plan; Hearth persists this identity with the attachment through Raft.
func ReviewReportTurnID(responsibilityID string, key ReviewKey, planned []string) string {
	ids := slices.Clone(planned)
	slices.Sort(ids)
	sum := sha256.Sum256([]byte(responsibilityID + "\x00" + key.scope() + "\x00" + strings.Join(ids, "\x00")))
	return "review-report-" + hex.EncodeToString(sum[:])
}

func reviewObservationKey(o *lobslawv1.ReviewObservation) string { return ReviewKeyOf(o).scope() }

func reviewReceiptKey(r *lobslawv1.ReviewReceipt) string {
	key := ReviewKeyOf(r).scope() + "/" + r.GetSliceId()
	if r.GetTaskRestartCount() > 0 {
		key += "/restart-" + strconv.FormatUint(uint64(r.GetTaskRestartCount()), 10)
	}
	return key
}

func reviewDecisionKey(d *lobslawv1.ReviewDecision) string {
	at := d.GetEvaluatedAt().AsTime().UnixNano()
	return fmt.Sprintf("%s/"+reviewDecisionTimeKey+"/%s", d.GetResponsibilityId(), at, ReviewKeyOf(d).scope()[:reviewDecisionHashSize*2])
}

func reviewDecisionPrefix(responsibilityID string) string { return responsibilityID + "/" }

func validTimestamp(ts *timestamppb.Timestamp) bool {
	return ts != nil && ts.CheckValid() == nil && ts.AsTime().Unix() > 0
}

func validateReviewList(name string, items []string, maxEntries, maxBytes int) error {
	if len(items) > maxEntries {
		return reviewInvalid("%s has %d entries, over %d", name, len(items), maxEntries)
	}
	for _, item := range items {
		if !plainText(item, maxBytes) {
			return reviewInvalid("%s entry", name)
		}
	}
	return nil
}

func validateReviewObservation(o *lobslawv1.ReviewObservation) error {
	if o == nil {
		return reviewInvalid("observation required")
	}
	if err := ReviewKeyOf(o).validate(); err != nil {
		return err
	}
	if !validTimestamp(o.FirstSeenAt) {
		return reviewInvalid("first seen time")
	}
	if o.SourceUpdatedAt != nil && o.SourceUpdatedAt.CheckValid() != nil {
		return reviewInvalid("source updated time")
	}
	return nil
}

func validateReviewReceipt(r *lobslawv1.ReviewReceipt) error {
	if r == nil {
		return reviewInvalid("receipt required")
	}
	if err := ReviewKeyOf(r).validate(); err != nil {
		return err
	}
	switch {
	case !reviewIDPattern.MatchString(r.SliceId):
		return reviewInvalid("slice id")
	case !plainText(r.Perspective, MaxReviewShortBytes):
		return reviewInvalid("perspective")
	case r.Status != lobslawv1.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_COMPLETE &&
		r.Status != lobslawv1.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_PARTIAL &&
		r.Status != lobslawv1.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_UNCERTAIN:
		return reviewInvalid("receipt status")
	case !validTimestamp(r.CreatedAt):
		return reviewInvalid("created time")
	case r.TaskRestartCount > MaxTaskRestarts || r.TaskRestartCount > 0 && (r.SliceId == reviewHeadCompleteSlice || r.TaskId == "" || r.InboxId == ""):
		return reviewInvalid("invalid task restart count")
	case r.Round > MaxReviewRounds:
		return reviewInvalid("round over %d", MaxReviewRounds)
	case r.TaskId != "" && !plainText(r.TaskId, MaxReviewIdentityBytes), r.InboxId != "" && !plainText(r.InboxId, MaxReviewIdentityBytes):
		return reviewInvalid("task or inbox id")
	}
	for _, check := range []error{
		validateReviewList("covered paths", r.CoveredPaths, MaxReviewPaths, MaxReviewPathBytes),
		validateReviewList("missing paths", r.MissingPaths, MaxReviewPaths, MaxReviewPathBytes),
		validateReviewList("call ids", r.ReceiptCallIds, MaxReviewCallIDs, MaxReviewShortBytes),
	} {
		if check != nil {
			return check
		}
	}
	if r.RecheckHeadSha != "" && !isLowerHexSHA(r.RecheckHeadSha) || r.RecheckBaseSha != "" && !isLowerHexSHA(r.RecheckBaseSha) {
		return reviewInvalid("recheck sha")
	}
	if r.Status == lobslawv1.ReviewReceiptStatus_REVIEW_RECEIPT_STATUS_COMPLETE &&
		(len(r.MissingPaths) != 0 || r.RecheckHeadSha != r.HeadSha || r.RecheckBaseSha != r.BaseSha) {
		return reviewInvalid("a complete receipt needs no missing paths and an unchanged recheck")
	}
	return nil
}

func validateReviewDecision(d *lobslawv1.ReviewDecision) error {
	if d == nil {
		return reviewInvalid("decision required")
	}
	if !reviewIDPattern.MatchString(d.ResponsibilityId) {
		return reviewInvalid("responsibility id")
	}
	if err := ReviewKeyOf(d).validate(); err != nil {
		return err
	}
	if !validTimestamp(d.EvaluatedAt) {
		return reviewInvalid("evaluated time")
	}
	if d.Mode != lobslawv1.ReviewMode_REVIEW_MODE_SHADOW && d.Mode != lobslawv1.ReviewMode_REVIEW_MODE_ACTIVE {
		return reviewInvalid("mode")
	}
	for name, reasons := range map[string][]string{"holds": d.Holds, "releases": d.Releases, "unknown": d.Unknown} {
		if err := validateReviewList(name, reasons, MaxReviewReasons, MaxReviewShortBytes); err != nil {
			return err
		}
	}
	if d.Eligible && (len(d.Holds) != 0 || len(d.Unknown) != 0) {
		return reviewInvalid("an eligible decision cannot carry holds or unknown evidence")
	}
	return nil
}

func validateReviewDuration(name string, d *durationpb.Duration) error {
	if d != nil && (d.AsDuration() < 0 || d.AsDuration() > MaxReviewDuration) {
		return reviewInvalid("%s outside 0 to %s", name, MaxReviewDuration)
	}
	return nil
}

func validateReviewResponsibility(r *lobslawv1.ReviewResponsibility) error {
	if r == nil {
		return reviewInvalid("responsibility required")
	}
	switch {
	case !reviewIDPattern.MatchString(r.Id):
		return reviewInvalid("responsibility id")
	case !plainText(r.Owner, MaxReviewIdentityBytes):
		return reviewInvalid("owner")
	case !botIDPattern.MatchString(r.BotId):
		return reviewInvalid("bot id")
	case len(r.Repositories) == 0 || len(r.Repositories) > MaxReviewRepositories:
		return reviewInvalid("repositories need 1 to %d entries", MaxReviewRepositories)
	case !plainText(r.ProfileSkill, MaxReviewIdentityBytes) || !plainText(r.ProfileVersion, MaxReviewIdentityBytes):
		return reviewInvalid("profile skill and version")
	case r.Mode != lobslawv1.ReviewMode_REVIEW_MODE_SHADOW && r.Mode != lobslawv1.ReviewMode_REVIEW_MODE_ACTIVE:
		return reviewInvalid("mode")
	}
	if _, ok := lobslawv1.ReviewStackPolicy_name[int32(r.StackPolicy)]; !ok {
		return reviewInvalid("stack policy")
	}
	for _, repo := range r.Repositories {
		if !reviewRepoPattern.MatchString(repo) {
			return reviewInvalid("repository must be lowercase owner/repo")
		}
	}
	for _, check := range []error{
		validateReviewList("author include", r.AuthorInclude, MaxReviewListEntries, MaxReviewShortBytes),
		validateReviewList("author exclude", r.AuthorExclude, MaxReviewListEntries, MaxReviewShortBytes),
		validateReviewList("required checks", r.RequiredChecks, MaxReviewListEntries, MaxReviewShortBytes),
		validateReviewList("perspectives", r.GetSlicePolicy().GetPerspectives(), MaxReviewListEntries, MaxReviewShortBytes),
		validateReviewDuration("quiet period", r.QuietPeriod),
		validateReviewDuration("follow-up timeout", r.FollowUpTimeout),
	} {
		if check != nil {
			return check
		}
	}
	if r.GetSlicePolicy().GetMaxFilesPerSlice() > MaxReviewPaths {
		return reviewInvalid("slice file limit over %d", MaxReviewPaths)
	}
	if r.ModeChangedBy != "" && !plainText(r.ModeChangedBy, MaxReviewIdentityBytes) || r.ModeReason != "" && !plainText(r.ModeReason, MaxReviewReasonBytes) {
		return reviewInvalid("mode change")
	}
	if r.ModeChangedAt != nil && r.ModeChangedAt.CheckValid() != nil {
		return reviewInvalid("mode change time")
	}
	return nil
}

// ReviewStateStore reads and writes contract 11 review state. Every write is a Raft proposal.
type ReviewStateStore struct {
	raft  *RaftNode
	store *Store
	now   func() time.Time
}

// ReviewStateOption configures a ReviewStateStore.
type ReviewStateOption func(*ReviewStateStore)

// WithReviewClock replaces the clock that stamps first-seen times.
func WithReviewClock(now func() time.Time) ReviewStateOption {
	return func(s *ReviewStateStore) { s.now = now }
}

// ReviewAdmissionsActive reports whether shadow review tasks can be admitted.
func (s *ReviewStateStore) ReviewAdmissionsActive() bool {
	if s == nil || s.store == nil {
		return false
	}
	state, err := s.store.ContractState()
	return err == nil && state.Active >= contractReviewAdmissions
}

// NewReviewStateStore wires the review state API to a node and its store.
func NewReviewStateStore(raft *RaftNode, store *Store, opts ...ReviewStateOption) *ReviewStateStore {
	s := &ReviewStateStore{raft: raft, store: store, now: time.Now}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// unreadable reports whether a failed read is only the buckets not existing below contract 11.
func (s *ReviewStateStore) unreadable(err error) bool {
	if err == nil {
		return false
	}
	state, stateErr := s.store.ContractState()
	return stateErr == nil && state.Active < contractReviewState
}

func (s *ReviewStateStore) propose(ctx context.Context, entry *lobslawv1.LogEntry) error {
	if s == nil || s.raft == nil || s.store == nil {
		return errors.New("review state: not wired")
	}
	raw, err := proto.Marshal(entry)
	if err != nil {
		return fmt.Errorf("review state: marshal: %w", err)
	}
	res, err := s.raft.ApplyOrForward(ctx, raw, reviewApplyTimeout)
	if err != nil {
		if errors.Is(err, ErrForwardRejected) {
			return fmt.Errorf("%w: %w", ErrReviewInvalid, err)
		}
		return fmt.Errorf("review state: raft apply: %w", err)
	}
	if applyErr, ok := res.(error); ok && applyErr != nil {
		return applyErr
	}
	return nil
}

func (s *ReviewStateStore) read[M reviewRecord](bucket, key string, want ReviewKey, dst M) (M, error) {
	var zero M
	raw, err := s.store.Get(bucket, key)
	if err != nil {
		if IsNotFound(err) || s.unreadable(err) {
			return zero, ErrReviewNotFound
		}
		return zero, err
	}
	if err := proto.Unmarshal(raw, dst); err != nil {
		return zero, fmt.Errorf("review state: decode %s/%s: %w", bucket, key, err)
	}
	if ReviewKeyOf(dst) != want {
		return zero, ErrReviewNotFound
	}
	return dst, nil
}

func (s *ReviewStateStore) readBack[M reviewRecord](ctx context.Context, bucket, key string, want ReviewKey, fresh func() M) (M, error) {
	ctx, cancel := context.WithTimeout(ctx, reviewReadBackTimeout)
	defer cancel()
	for {
		got, err := s.read(bucket, key, want, fresh())
		if !errors.Is(err, ErrReviewNotFound) {
			return got, err
		}
		select {
		case <-ctx.Done():
			var zero M
			return zero, fmt.Errorf("review state: write not visible locally: %w", ctx.Err())
		case <-time.After(reviewReadBackInterval):
		}
	}
}

func createReviewOnce[M reviewRecord](ctx context.Context, s *ReviewStateStore, bucket, key string, rec M, entry *lobslawv1.LogEntry) (M, error) {
	want := ReviewKeyOf(rec)
	fresh := func() M { return rec.ProtoReflect().New().Interface().(M) }
	if existing, err := s.read(bucket, key, want, fresh()); err == nil || !errors.Is(err, ErrReviewNotFound) {
		return existing, err
	}
	if err := s.propose(ctx, entry); err != nil {
		var zero M
		return zero, err
	}
	return s.readBack(ctx, bucket, key, want, fresh)
}

// Observe stamps the first sighting of a head, or returns the record already held for it.
func (s *ReviewStateStore) Observe(ctx context.Context, in *lobslawv1.ReviewObservation) (*lobslawv1.ReviewObservation, error) {
	if in == nil {
		return nil, reviewInvalid("observation required")
	}
	rec := proto.Clone(in).(*lobslawv1.ReviewObservation)
	rec.FirstSeenAt = timestamppb.New(s.now())
	if err := validateReviewObservation(rec); err != nil {
		return nil, err
	}
	key := reviewObservationKey(rec)
	entry := &lobslawv1.LogEntry{Op: lobslawv1.LogOp_LOG_OP_PUT, Id: key, Payload: &lobslawv1.LogEntry_ReviewObservation{ReviewObservation: rec}}
	return createReviewOnce(ctx, s, BucketReviewObservations, key, rec, entry)
}

// GetObservation returns the observation for exactly this key, or ErrReviewNotFound.
func (s *ReviewStateStore) GetObservation(ctx context.Context, key ReviewKey) (*lobslawv1.ReviewObservation, error) {
	if err := errors.Join(ctx.Err(), key.validate()); err != nil {
		return nil, err
	}
	return s.read(BucketReviewObservations, key.scope(), key, new(lobslawv1.ReviewObservation))
}

// PutReceipt records a slice receipt once; an existing receipt is returned unchanged.
func (s *ReviewStateStore) PutReceipt(ctx context.Context, in *lobslawv1.ReviewReceipt) (*lobslawv1.ReviewReceipt, error) {
	if err := validateReviewReceipt(in); err != nil {
		return nil, err
	}
	rec := proto.Clone(in).(*lobslawv1.ReviewReceipt)
	key := reviewReceiptKey(rec)
	entry := &lobslawv1.LogEntry{Op: lobslawv1.LogOp_LOG_OP_PUT, Id: key, Payload: &lobslawv1.LogEntry_ReviewReceipt{ReviewReceipt: rec}}
	return createReviewOnce(ctx, s, BucketReviewReceipts, key, rec, entry)
}

// scan collects matching records inside one read transaction so consumers never hold it.
func (s *ReviewStateStore) scan[T any, PT interface {
	*T
	proto.Message
}](bucket, prefix string, keep func(PT) bool) ([]PT, error) {
	var out []PT
	err := s.store.ForEachPrefix(bucket, prefix, func(key string, raw []byte) error {
		rec := PT(new(T))
		if err := proto.Unmarshal(raw, rec); err != nil {
			return fmt.Errorf("review state: decode %s/%s: %w", bucket, key, err)
		}
		if keep(rec) {
			out = append(out, rec)
		}
		return nil
	})
	if s.unreadable(err) {
		return nil, nil
	}
	return out, err
}

func yieldAll[T any](recs []T, err error) iter.Seq2[T, error] {
	return func(yield func(T, error) bool) {
		if err != nil {
			var zero T
			yield(zero, err)
			return
		}
		for _, rec := range recs {
			if !yield(rec, nil) {
				return
			}
		}
	}
}

// Receipts yields the receipts for exactly this head, base and profile.
func (s *ReviewStateStore) Receipts(ctx context.Context, key ReviewKey) iter.Seq2[*lobslawv1.ReviewReceipt, error] {
	if err := errors.Join(ctx.Err(), key.validate()); err != nil {
		return yieldAll[*lobslawv1.ReviewReceipt](nil, err)
	}
	recs, err := s.scan[lobslawv1.ReviewReceipt](BucketReviewReceipts, key.scope()+"/", func(r *lobslawv1.ReviewReceipt) bool { return ReviewKeyOf(r) == key })
	return yieldAll(recs, err)
}

// SaveResponsibility is compare-and-swap on rec.Revision: zero creates, anything else updates that revision.
func (s *ReviewStateStore) SaveResponsibility(ctx context.Context, rec *lobslawv1.ReviewResponsibility) (*lobslawv1.ReviewResponsibility, error) {
	if err := validateReviewResponsibility(rec); err != nil {
		return nil, err
	}
	after := proto.Clone(rec).(*lobslawv1.ReviewResponsibility)
	expected := rec.Revision
	entry := &lobslawv1.LogEntry{Op: lobslawv1.LogOp_LOG_OP_CLAIM, Id: rec.Id, ExpectedRevision: &expected, Payload: &lobslawv1.LogEntry_ReviewResponsibility{ReviewResponsibility: after}}
	if err := s.propose(ctx, entry); err != nil {
		return nil, err
	}
	after.Revision = expected + 1
	return after, nil
}

// GetResponsibility returns a responsibility only when owner and bot match.
func (s *ReviewStateStore) GetResponsibility(ctx context.Context, owner, botID, id string) (*lobslawv1.ReviewResponsibility, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !reviewIDPattern.MatchString(id) || owner == "" {
		return nil, ErrReviewNotFound
	}
	raw, err := s.store.Get(BucketReviewResponsibilities, id)
	if err != nil {
		if IsNotFound(err) || s.unreadable(err) {
			return nil, ErrReviewNotFound
		}
		return nil, err
	}
	var rec lobslawv1.ReviewResponsibility
	if err := proto.Unmarshal(raw, &rec); err != nil {
		return nil, fmt.Errorf("review state: decode responsibility %s: %w", id, err)
	}
	if rec.Owner != owner || rec.BotId != botID {
		return nil, ErrReviewNotFound
	}
	return &rec, nil
}

// ListResponsibilities yields one owner's responsibilities, narrowed to a bot when botID is set.
func (s *ReviewStateStore) ListResponsibilities(ctx context.Context, owner, botID string) iter.Seq2[*lobslawv1.ReviewResponsibility, error] {
	if err := ctx.Err(); err != nil {
		return yieldAll[*lobslawv1.ReviewResponsibility](nil, err)
	}
	if owner == "" {
		return yieldAll[*lobslawv1.ReviewResponsibility](nil, reviewInvalid("owner required"))
	}
	recs, err := s.scan[lobslawv1.ReviewResponsibility](BucketReviewResponsibilities, "", func(r *lobslawv1.ReviewResponsibility) bool {
		return r.Owner == owner && (botID == "" || r.BotId == botID)
	})
	return yieldAll(recs, err)
}

// DeleteResponsibility retires a responsibility at exactly the given revision; its ID is retired for good and its decisions go with it.
func (s *ReviewStateStore) DeleteResponsibility(ctx context.Context, owner, botID, id string, revision uint64) error {
	if _, err := s.GetResponsibility(ctx, owner, botID, id); err != nil {
		return err
	}
	target := &lobslawv1.ReviewResponsibility{Id: id, Owner: owner, BotId: botID}
	entry := &lobslawv1.LogEntry{Op: lobslawv1.LogOp_LOG_OP_DELETE, Id: id, ExpectedRevision: &revision, Payload: &lobslawv1.LogEntry_ReviewResponsibility{ReviewResponsibility: target}}
	return s.propose(ctx, entry)
}

// AppendDecision records an evaluation for a live responsibility; the FSM prunes the log to the newest decisions in the same apply.
func (s *ReviewStateStore) AppendDecision(ctx context.Context, in *lobslawv1.ReviewDecision) error {
	if err := validateReviewDecision(in); err != nil {
		return err
	}
	rec := proto.Clone(in).(*lobslawv1.ReviewDecision)
	return s.propose(ctx, &lobslawv1.LogEntry{Op: lobslawv1.LogOp_LOG_OP_PUT, Id: reviewDecisionKey(rec), Payload: &lobslawv1.LogEntry_ReviewDecision{ReviewDecision: rec}})
}

// Decisions yields a responsibility's retained decisions, newest first.
func (s *ReviewStateStore) Decisions(ctx context.Context, owner, botID, responsibilityID string) iter.Seq2[*lobslawv1.ReviewDecision, error] {
	if _, err := s.GetResponsibility(ctx, owner, botID, responsibilityID); err != nil {
		return yieldAll[*lobslawv1.ReviewDecision](nil, err)
	}
	var recs []*lobslawv1.ReviewDecision
	prefix := reviewDecisionPrefix(responsibilityID)
	err := s.store.view(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(BucketReviewDecisions))
		if b == nil {
			return fmt.Errorf("bucket %q not found", BucketReviewDecisions)
		}
		c := b.Cursor()
		upper := []byte(responsibilityID + "0")
		var k, v []byte
		if after, _ := c.Seek(upper); after != nil {
			k, v = c.Prev()
		} else {
			k, v = c.Last()
		}
		var buf []byte
		for ; k != nil && bytes.HasPrefix(k, []byte(prefix)) && len(recs) < MaxReviewDecisionsPerResponsibility; k, v = c.Prev() {
			plain, err := s.store.openStored(buf, v)
			if err != nil {
				return fmt.Errorf("%s/%s: %w", BucketReviewDecisions, k, err)
			}
			buf = plain
			rec := new(lobslawv1.ReviewDecision)
			if err := proto.Unmarshal(plain, rec); err != nil {
				return fmt.Errorf("review state: decode decision %s: %w", k, err)
			}
			if rec.ResponsibilityId == responsibilityID && rec.Owner == owner && rec.BotId == botID {
				recs = append(recs, rec)
			}
		}
		return nil
	})
	return yieldAll(recs, err)
}
