package memory

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/ids"
	"github.com/jmylchreest/lobslaw/internal/profilememory"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

const (
	ProfileReviewInterval = 10
	maxProfileEvidence    = 2 * ProfileReviewInterval
	ProfileReviewAttempts = 2
	profileReviewLease    = 2 * time.Minute
	profileScanPage       = 128
)

func (s *Store) ProfileMemoryActive() bool {
	state, err := s.ContractState()
	return err == nil && state.Active >= contractProfileMemory
}

// ProfileTurn is supplied by a trusted channel, outside the provider request.
type ProfileTurn struct {
	Generation string
	Text       string
	Scope      string
	Order      uint64
	EventUnix  int64
	Resume     bool
	Complete   bool
}

func (p ProfileTurn) addTo(appendRecord *pb.SessionAppendRecord, turnID string, edit bool) {
	if p.Resume {
		appendRecord.ProfileResumeTurn = turnID
		appendRecord.ProfileComplete = p.Complete
		return
	}
	if edit {
		appendRecord.ProfileEditTurn = turnID
	}
	if p.Generation == "" || p.Order == 0 || p.Text == "" {
		return
	}
	message := appendRecord.Messages[0]
	if !profileUserMessage(message) || profileUserText(message.Content, len(p.Text)) != p.Text {
		return
	}
	digest := sha256.Sum256([]byte(p.Text))
	appendRecord.ProfileGeneration = p.Generation
	appendRecord.ProfileComplete = p.Complete
	appendRecord.ProfileSource = &pb.ProfileReviewSource{
		TurnId: turnID, Seq: message.Seq, Digest: digest[:], Scope: p.Scope, EventOrder: p.Order, EventUnix: p.EventUnix,
		TextBytes: uint32(len(p.Text)),
	}
}

func profileUserMessage(msg *pb.SessionMessage) bool {
	return msg.GetRole() == "user" && !msg.GetUntrustedExposure() &&
		msg.GetConnectorProvenance() == pb.ConnectorProvenance_CONNECTOR_PROVENANCE_CLEAN
}

// The agent prepends recall to the user message. Only the authenticated
// channel text at the end is evidence; the review must never see the prefix.
func profileUserText(content string, size int) string {
	if size <= 0 || size > len(content) {
		return ""
	}
	start := len(content) - size
	if start != 0 && !strings.HasSuffix(content[:start], "\n\n") {
		return ""
	}
	return content[start:]
}

func (b *StoreBatch) recordProfileEvidence(appendRecord *pb.SessionAppendRecord) error {
	if appendRecord.ProfileSource == nil && appendRecord.ProfileResumeTurn == "" && appendRecord.ProfileEditTurn == "" {
		return nil
	}
	id, user := appendRecord.Session.GetId(), appendRecord.Session.GetUserId()
	var profile pb.PinnedMemory
	if err := b.readProfileRecord(BucketPinned, pinnedKey(PinnedProfile, user), &profile); err != nil {
		return err
	}
	state := profile.GetProfileMemory()
	if user == "" || !state.GetEnabled() {
		return nil
	}
	var window pb.ProfileReviewWindow
	if err := b.readProfileRecord(bucketProfileReviews, id, &window); err != nil {
		return err
	}
	if window.UserId != user {
		window = pb.ProfileReviewWindow{SessionId: id, UserId: user}
	}
	if window.Generation != state.Generation {
		window = pb.ProfileReviewWindow{
			SessionId: id, UserId: user, Generation: state.Generation,
			LastEventOrder: window.LastEventOrder,
		}
	}
	source := appendRecord.ProfileSource
	if source != nil && source.EventUnix <= state.EvidenceAfterUnix {
		source = nil
	}
	switch {
	case appendRecord.ProfileEditTurn != "":
		editProfileSource(&window, appendRecord.ProfileEditTurn, source, appendRecord.ProfileGeneration, appendRecord.ProfileComplete)
	case appendRecord.ProfileResumeTurn != "":
		if !appendRecord.ProfileComplete {
			return nil
		}
		for i, pending := range window.Paused {
			if pending.TurnId == appendRecord.ProfileResumeTurn {
				window.Ready = appendProfileSource(window.Ready, pending)
				window.Paused = slices.Delete(window.Paused, i, i+1)
				break
			}
		}
	case source != nil && appendRecord.ProfileGeneration == window.Generation && source.EventOrder > window.LastEventOrder:
		window.LastEventOrder = source.EventOrder
		if appendRecord.ProfileComplete {
			window.Ready = appendProfileSource(window.Ready, source)
		} else {
			window.Paused = appendProfileSource(window.Paused, source)
		}
	default:
		return nil
	}
	return b.putProfileRecord(bucketProfileReviews, id, &window)
}

// An edit never creates a second receipt. A claimed window keeps its original
// sequence references; commit drops any source which the edit invalidated.
func editProfileSource(window *pb.ProfileReviewWindow, turnID string, source *pb.ProfileReviewSource, generation string, complete bool) {
	for i, pending := range window.Paused {
		if pending.TurnId == turnID {
			window.Paused = slices.Delete(window.Paused, i, i+1)
			if source != nil && generation == window.Generation {
				if complete {
					window.Ready = appendProfileSource(window.Ready, source)
				} else {
					window.Paused = appendProfileSource(window.Paused, source)
				}
			}
			return
		}
	}
	for i, ready := range window.Ready {
		if ready.TurnId == turnID && (window.Claim == "" || i >= ProfileReviewInterval) {
			if source != nil && generation == window.Generation && complete {
				window.Ready[i] = source
			} else {
				window.Ready = slices.Delete(window.Ready, i, i+1)
				if source != nil && generation == window.Generation {
					window.Paused = appendProfileSource(window.Paused, source)
				}
			}
			return
		}
	}
}

func appendProfileSource(list []*pb.ProfileReviewSource, source *pb.ProfileReviewSource) []*pb.ProfileReviewSource {
	if len(list) >= maxProfileEvidence {
		return list
	}
	return append(list, source)
}

func (b *StoreBatch) readProfileRecord(bucket, key string, msg proto.Message) error {
	bkt := b.tx.Bucket([]byte(bucket))
	if bkt == nil {
		return fmt.Errorf("%w: missing %s bucket", ErrStorage, bucket)
	}
	sealed := bkt.Get([]byte(key))
	if sealed == nil {
		return nil
	}
	raw, err := b.store.openStored(nil, sealed)
	if err != nil {
		return err
	}
	if err := proto.Unmarshal(raw, msg); err != nil {
		return fmt.Errorf("%w: decode %s: %w", ErrStorage, bucket, err)
	}
	return nil
}

func (b *StoreBatch) putProfileRecord(bucket, key string, msg proto.Message) error {
	raw, err := proto.MarshalOptions{Deterministic: true}.Marshal(msg)
	if err != nil {
		return fmt.Errorf("encode %s: %w", bucket, err)
	}
	return b.Put(bucket, key, raw)
}

func (b *StoreBatch) profileSourceText(window *pb.ProfileReviewWindow, source *pb.ProfileReviewSource) (string, error) {
	var msg pb.SessionMessage
	if err := b.readProfileRecord(BucketSessionMessages, sessionMessageKey(window.SessionId, source.Seq), &msg); err != nil {
		return "", err
	}
	text := profileUserText(msg.Content, int(source.TextBytes))
	digest := sha256.Sum256([]byte(text))
	if !profileUserMessage(&msg) || msg.TurnId != source.TurnId || text == "" || !bytes.Equal(digest[:], source.Digest) {
		return "", nil
	}
	return text, nil
}

func (f *FSM) applyProfileReview(update *pb.ProfileReviewUpdate) error {
	if update.SessionId == "" || update.Claim == "" || update.Generation == "" || len(update.Facts) > len(profilememory.Fields()) {
		return errors.New("invalid profile review update")
	}
	return f.batch(func(b *StoreBatch) error {
		var window pb.ProfileReviewWindow
		if err := b.readProfileRecord(bucketProfileReviews, update.SessionId, &window); err != nil {
			return err
		}
		if window.Generation != update.Generation || len(window.Ready) < ProfileReviewInterval {
			return ErrClaimConflict
		}
		var profile pb.PinnedMemory
		if err := b.readProfileRecord(BucketPinned, pinnedKey(PinnedProfile, window.UserId), &profile); err != nil {
			return err
		}
		state := profile.GetProfileMemory()
		if !state.GetEnabled() || state.Generation != window.Generation {
			return ErrClaimConflict
		}
		if !update.Finish {
			if window.Claim != "" && update.NowUnix < window.LeaseUntilUnix {
				return ErrClaimConflict
			}
			window.Claim = update.Claim
			window.LeaseUntilUnix = update.NowUnix + int64(profileReviewLease/time.Second)
			window.Attempts++
			return b.putProfileRecord(bucketProfileReviews, window.SessionId, &window)
		}
		if window.Claim != update.Claim || update.NowUnix >= window.LeaseUntilUnix {
			return ErrClaimConflict
		}
		if profile.Revision == update.ProfileRevision && update.ProfileCap > 0 && len(update.Facts) != 0 {
			added, err := b.applyProfileFacts(&window, &profile, update.Facts, int(update.ProfileCap))
			if err != nil {
				return err
			}
			if added {
				profile.Revision++
				profile.UpdatedAt = timestamppb.New(time.Unix(update.NowUnix, 0))
				if err := b.putProfileRecord(BucketPinned, profile.Id, &profile); err != nil {
					return err
				}
			}
		}
		window.Claim, window.LeaseUntilUnix, window.Attempts = "", 0, 0
		window.Ready = window.Ready[ProfileReviewInterval:]
		return b.putProfileRecord(bucketProfileReviews, window.SessionId, &window)
	})
}

func (b *StoreBatch) applyProfileFacts(window *pb.ProfileReviewWindow, profile *pb.PinnedMemory, facts []*pb.ProfileReviewFact, capacity int) (bool, error) {
	state := profile.ProfileMemory
	used := renderedLen(profile.Entries) + renderedLen(profilememory.Entries(state.GetLearned()))
	evidence := make(map[uint64]string, ProfileReviewInterval)
	for _, source := range window.Ready[:ProfileReviewInterval] {
		text, err := b.profileSourceText(window, source)
		if err != nil {
			return false, err
		}
		evidence[source.Seq] = text
	}
	added := false
	// Deterministic order makes capacity outcomes independent of model ordering.
	slices.SortFunc(facts, func(a, b *pb.ProfileReviewFact) int { return cmp.Compare(a.GetField(), b.GetField()) })
	for _, fact := range facts {
		field, value := fact.GetField(), fact.GetValue()
		entry := profilememory.Entry(field, value)
		if entry == "" || state.Learned[field] != "" || profilememory.ManualOverlap(profile.Entries, field) {
			continue
		}
		size := renderedLen([]string{entry})
		if !profilememory.Fact(evidence[fact.SourceSeq], field, value) || profilememory.Conflicts(evidence, field, value) || used+size > capacity {
			continue
		}
		if state.Learned == nil {
			state.Learned = make(map[string]string)
		}
		state.Learned[field] = value
		used += size
		added = true
	}
	return added, nil
}

// ProfileReviewStore supplies a bounded window to the leader-owned worker.
type ProfileReviewStore struct {
	raft   *RaftNode
	pinned *PinnedStore
	after  string // owned by the one review worker; the durable claim is separate
}

func NewProfileReviewStore(raft *RaftNode, pinned *PinnedStore) *ProfileReviewStore {
	return &ProfileReviewStore{raft: raft, pinned: pinned}
}

func (s *ProfileReviewStore) Active() bool { return s.pinned.store.ProfileMemoryActive() }

func (s *ProfileReviewStore) Next(ctx context.Context) (*pb.ProfileReviewWindow, error) {
	if !s.Active() {
		return nil, types.ErrNotFound
	}
	var next *pb.ProfileReviewWindow
	now := time.Now().Unix()
	err := s.pinned.store.view(func(tx *bolt.Tx) error {
		b := &StoreBatch{store: s.pinned.store, tx: tx}
		bucket := tx.Bucket([]byte(bucketProfileReviews))
		if bucket == nil {
			return types.ErrNotFound
		}
		c := bucket.Cursor()
		key, raw := c.Seek([]byte(s.after))
		if string(key) == s.after {
			key, raw = c.Next()
		}
		var buffer []byte
		for scanned := 0; key != nil && scanned < profileScanPage; scanned++ {
			if err := ctx.Err(); err != nil {
				return err
			}
			s.after = string(key)
			record, err := s.pinned.store.openStored(buffer[:0], raw)
			if err != nil {
				return err
			}
			buffer = record
			key, raw = c.Next()
			var w pb.ProfileReviewWindow
			if err := proto.Unmarshal(record, &w); err != nil {
				return fmt.Errorf("decode profile review window: %w", err)
			}
			if len(w.Ready) < ProfileReviewInterval || w.LeaseUntilUnix > now {
				continue
			}
			var profile pb.PinnedMemory
			if err := b.readProfileRecord(BucketPinned, pinnedKey(PinnedProfile, w.UserId), &profile); err != nil {
				return err
			}
			if state := profile.GetProfileMemory(); state.GetEnabled() && state.Generation == w.Generation {
				next = &w
				return nil
			}
		}
		if key == nil {
			s.after = ""
		}
		return types.ErrNotFound
	})
	return next, err
}

func (s *ProfileReviewStore) Claim(ctx context.Context, w *pb.ProfileReviewWindow) (string, error) {
	claim := ids.New()
	err := s.update(ctx, &pb.ProfileReviewUpdate{SessionId: w.SessionId, Generation: w.Generation, Claim: claim})
	return claim, err
}

func (s *ProfileReviewStore) Read(w *pb.ProfileReviewWindow, claim string) (*pb.PinnedMemory, map[uint64]string, error) {
	profile := new(pb.PinnedMemory)
	text := make(map[uint64]string, ProfileReviewInterval)
	err := s.pinned.store.view(func(tx *bolt.Tx) error {
		b := &StoreBatch{store: s.pinned.store, tx: tx}
		if err := b.readProfileRecord(BucketPinned, pinnedKey(PinnedProfile, w.UserId), profile); err != nil {
			return err
		}
		if state := profile.GetProfileMemory(); !state.GetEnabled() || state.Generation != w.Generation {
			return ErrClaimConflict
		}
		var current pb.ProfileReviewWindow
		if err := b.readProfileRecord(bucketProfileReviews, w.SessionId, &current); err != nil {
			return err
		}
		if current.Claim != claim || len(current.Ready) < ProfileReviewInterval {
			return ErrClaimConflict
		}
		for _, source := range current.Ready[:ProfileReviewInterval] {
			content, err := b.profileSourceText(&current, source)
			if err != nil {
				return err
			}
			if profilememory.Match(content) {
				text[source.Seq] = content
			}
		}
		return nil
	})
	return profile, text, err
}

func (s *ProfileReviewStore) Finish(ctx context.Context, w *pb.ProfileReviewWindow, claim string, rev uint64, facts []*pb.ProfileReviewFact) error {
	return s.update(ctx, &pb.ProfileReviewUpdate{
		SessionId: w.SessionId, Generation: w.Generation, Claim: claim, Finish: true,
		ProfileRevision: rev, Facts: facts, ProfileCap: uint32(s.pinned.Cap(PinnedProfile)),
	})
}

func (s *ProfileReviewStore) update(ctx context.Context, update *pb.ProfileReviewUpdate) error {
	update.NowUnix = time.Now().Unix()
	raw, err := proto.Marshal(&pb.LogEntry{Op: pb.LogOp_LOG_OP_PUT, Id: update.SessionId, Payload: &pb.LogEntry_ProfileReviewUpdate{ProfileReviewUpdate: update}})
	if err != nil {
		return fmt.Errorf("encode profile review: %w", err)
	}
	res, err := s.raft.ApplyContext(ctx, raw, pinnedApplyTimeout)
	if err != nil {
		return fmt.Errorf("commit profile review: %w", err)
	}
	if err, ok := res.(error); ok {
		return err
	}
	return nil
}
