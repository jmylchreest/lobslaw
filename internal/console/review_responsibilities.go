package console

import (
	"cmp"
	"context"
	"crypto/rand"
	"fmt"
	"iter"
	"slices"
	"strings"
	"time"
	"unicode"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/pkg/config"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// Bounds and defaults for a responsibility's durations and mode-change reason.
const (
	DefaultReviewQuietPeriod     = 15 * time.Minute
	DefaultReviewFollowUpTimeout = 72 * time.Hour
	MinReviewFollowUpTimeout     = time.Hour
	// MaxReviewDuration mirrors the store's bound, which console cannot import.
	MaxReviewDuration = 30 * 24 * time.Hour
	// MaxReviewReasonBytes mirrors the store's bound on a recorded mode-change reason.
	MaxReviewReasonBytes = 512

	// DefaultReviewDiscoverySchedule is how often a new responsibility looks for pull requests.
	DefaultReviewDiscoverySchedule = "@every 15m"
	scheduleStateUnknown           = "unknown"

	reviewIDPrefix    = "rr-"
	reviewModePrefix  = "REVIEW_MODE_"
	reviewStackPrefix = "REVIEW_STACK_POLICY_"
)

// ReviewScheduleSpec is the cadence and rules paths a schedule write sets; an empty field keeps what is stored.
type ReviewScheduleSpec struct {
	Cadence string
	Rules   []string
}

// ReviewScheduleView is the wire shape of a responsibility's discovery schedule.
type ReviewScheduleView struct {
	State       string   `json:"state"`
	Cadence     string   `json:"cadence,omitempty"`
	RulesPaths  []string `json:"rules_paths,omitempty"`
	NextRun     string   `json:"next_run,omitempty"`
	LastRun     string   `json:"last_run,omitempty"`
	LastError   string   `json:"last_error,omitempty"`
	LastOutcome string   `json:"last_outcome,omitempty"`
}

// ReviewSchedules owns the scheduled task of each responsibility; writes are idempotent and refuse a task the responsibility's owner does not own.
type ReviewSchedules interface {
	// CheckSchedule validates a spec without writing, so a bad one is refused before any record changes.
	CheckSchedule(spec ReviewScheduleSpec) error
	// ReconcileSchedule creates or edits the schedule to match the responsibility; repeating it is a no-op.
	ReconcileSchedule(ctx context.Context, rec *pb.ReviewResponsibility, spec ReviewScheduleSpec) error
	// RemoveSchedule deletes the schedule; one that is already gone is success.
	RemoveSchedule(ctx context.Context, owner, botID, id string) error
	// ReviewSchedule reports the schedule, or state "missing" when it does not exist.
	ReviewSchedule(ctx context.Context, owner, botID, id string) (ReviewScheduleView, error)
}

// ReviewStore is the replicated responsibility state; the store enforces revision checks and per-owner bounds.
type ReviewStore interface {
	ReviewSchedules
	SaveResponsibility(ctx context.Context, rec *pb.ReviewResponsibility) (*pb.ReviewResponsibility, error)
	GetResponsibility(ctx context.Context, owner, botID, id string) (*pb.ReviewResponsibility, error)
	ListResponsibilities(ctx context.Context, owner, botID string) iter.Seq2[*pb.ReviewResponsibility, error]
	DeleteResponsibility(ctx context.Context, owner, botID, id string, revision uint64) error
	// Decisions yields the retained shadow decisions of one responsibility, bound to its owner and bot.
	Decisions(ctx context.Context, owner, botID, id string) iter.Seq2[*pb.ReviewDecision, error]
	// ModeHistory yields the recorded mode changes of one responsibility, bound to its owner and bot.
	ModeHistory(ctx context.Context, owner, botID, id string) iter.Seq2[*pb.ReviewModeChange, error]
}

// ReviewSkills resolves the version a profile skill is pinned to.
type ReviewSkills interface {
	ProfileVersion(name string) (version string, ok bool, err error)
}

// ReviewSlicePolicyView is how one head is split into review slices.
type ReviewSlicePolicyView struct {
	MaxFilesPerSlice uint32   `json:"max_files_per_slice"`
	Perspectives     []string `json:"perspectives"`
}

// ReviewResponsibilityView is the wire shape of a responsibility.
type ReviewResponsibilityView struct {
	ID                    string                `json:"id"`
	BotID                 string                `json:"bot_id"`
	Repositories          []string              `json:"repositories"`
	OwnAuthorRepositories []string              `json:"own_author_repositories"`
	AuthorInclude         []string              `json:"author_include"`
	AuthorExclude         []string              `json:"author_exclude"`
	ProfileSkill          string                `json:"profile_skill"`
	ProfileVersion        string                `json:"profile_version"`
	QuietPeriod           string                `json:"quiet_period"`
	FollowUpTimeout       string                `json:"follow_up_timeout"`
	RequiredChecks        []string              `json:"required_checks"`
	StackPolicy           string                `json:"stack_policy"`
	SlicePolicy           ReviewSlicePolicyView `json:"slice_policy"`
	Mode                  string                `json:"mode"`
	Schedule              *ReviewScheduleView   `json:"schedule,omitempty"`
	ModeChangedBy         string                `json:"mode_changed_by,omitempty"`
	ModeChangedAt         string                `json:"mode_changed_at,omitempty"`
	ModeReason            string                `json:"mode_reason,omitempty"`
	Revision              uint64                `json:"revision"`
}

// ReviewResponsibilityInput is a create body; the ID, owner, bot, mode and revision are never read from it.
type ReviewResponsibilityInput struct {
	Repositories          []string               `json:"repositories"`
	OwnAuthorRepositories []string               `json:"own_author_repositories"`
	AuthorInclude         []string               `json:"author_include"`
	AuthorExclude         []string               `json:"author_exclude"`
	ProfileSkill          string                 `json:"profile_skill"`
	QuietPeriod           string                 `json:"quiet_period"`
	FollowUpTimeout       string                 `json:"follow_up_timeout"`
	RequiredChecks        []string               `json:"required_checks"`
	StackPolicy           string                 `json:"stack_policy"`
	SlicePolicy           *ReviewSlicePolicyView `json:"slice_policy"`
	// Schedule is a cron expression or descriptor; RulesPaths are the repository rules the profile reviews against. Both belong to the discovery schedule.
	Schedule   string   `json:"schedule"`
	RulesPaths []string `json:"rules_paths"`
}

// ReviewResponsibilityPatch changes only the fields it names; naming profile_skill re-pins its version.
type ReviewResponsibilityPatch struct {
	Repositories          *[]string              `json:"repositories"`
	OwnAuthorRepositories *[]string              `json:"own_author_repositories"`
	AuthorInclude         *[]string              `json:"author_include"`
	AuthorExclude         *[]string              `json:"author_exclude"`
	ProfileSkill          *string                `json:"profile_skill"`
	QuietPeriod           *string                `json:"quiet_period"`
	FollowUpTimeout       *string                `json:"follow_up_timeout"`
	RequiredChecks        *[]string              `json:"required_checks"`
	StackPolicy           *string                `json:"stack_policy"`
	SlicePolicy           *ReviewSlicePolicyView `json:"slice_policy"`
	Schedule              *string                `json:"schedule"`
	RulesPaths            *[]string              `json:"rules_paths"`
	Revision              *uint64                `json:"revision"`
}

// ReviewModeChange is a cutover (shadow to active) or rollback (active to shadow).
type ReviewModeChange struct {
	Mode     string  `json:"mode"`
	Reason   string  `json:"reason"`
	Revision *uint64 `json:"revision"`
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func enumName(name, prefix string) string { return strings.ToLower(strings.TrimPrefix(name, prefix)) }

func parseEnum(values map[string]int32, prefix, s string) (int32, bool) {
	v, ok := values[prefix+strings.ToUpper(s)]
	return v, ok && v != 0
}

// ReviewResponsibilityViewOf renders a stored responsibility.
func ReviewResponsibilityViewOf(r *pb.ReviewResponsibility) ReviewResponsibilityView {
	v := ReviewResponsibilityView{
		ID: r.GetId(), BotID: r.GetBotId(), Repositories: nonNil(r.GetRepositories()),
		OwnAuthorRepositories: nonNil(r.GetOwnAuthorRepositories()),
		AuthorInclude:         nonNil(r.GetAuthorInclude()), AuthorExclude: nonNil(r.GetAuthorExclude()),
		ProfileSkill: r.GetProfileSkill(), ProfileVersion: r.GetProfileVersion(),
		QuietPeriod: r.GetQuietPeriod().AsDuration().String(), FollowUpTimeout: r.GetFollowUpTimeout().AsDuration().String(),
		RequiredChecks: nonNil(r.GetRequiredChecks()), StackPolicy: enumName(r.GetStackPolicy().String(), reviewStackPrefix),
		SlicePolicy:   ReviewSlicePolicyView{MaxFilesPerSlice: r.GetSlicePolicy().GetMaxFilesPerSlice(), Perspectives: nonNil(r.GetSlicePolicy().GetPerspectives())},
		Mode:          enumName(r.GetMode().String(), reviewModePrefix),
		ModeChangedBy: r.GetModeChangedBy(), ModeReason: r.GetModeReason(), Revision: r.GetRevision(),
	}
	if ts := r.GetModeChangedAt(); ts != nil {
		v.ModeChangedAt = ts.AsTime().UTC().Format(rfc3339)
	}
	return v
}

func (s *Service) reviewScope(ctx context.Context, claims *types.Claims, botID string) (owner string, err error) {
	if _, err = s.ownedBot(ctx, claims, botID); err != nil {
		return "", err
	}
	if s.cfg.Reviews == nil {
		return "", ErrUnavailable
	}
	return caller(ctx, claims)
}

// ReviewResponsibilities lists the caller's responsibilities on one owned bot.
func (s *Service) ReviewResponsibilities(ctx context.Context, claims *types.Claims, botID string) ([]ReviewResponsibilityView, error) {
	owner, err := s.reviewScope(ctx, claims, botID)
	if err != nil {
		return nil, err
	}
	out := []ReviewResponsibilityView{}
	for rec, err := range s.cfg.Reviews.ListResponsibilities(ctx, owner, botID) {
		if err != nil {
			return nil, err
		}
		out = append(out, s.withSchedule(ctx, owner, ReviewResponsibilityViewOf(rec)))
	}
	return out, nil
}

// withSchedule adds the schedule's state, so a responsibility whose schedule is missing or paused is never silent.
func (s *Service) withSchedule(ctx context.Context, owner string, v ReviewResponsibilityView) ReviewResponsibilityView {
	sched, err := s.cfg.Reviews.ReviewSchedule(ctx, owner, v.BotID, v.ID)
	if err != nil {
		sched = ReviewScheduleView{State: scheduleStateUnknown}
	}
	v.Schedule = &sched
	return v
}

// ReviewResponsibility reads one responsibility on an owned bot.
func (s *Service) ReviewResponsibility(ctx context.Context, claims *types.Claims, botID, id string) (ReviewResponsibilityView, error) {
	rec, owner, err := s.reviewRecord(ctx, claims, botID, id)
	if err != nil {
		return ReviewResponsibilityView{}, err
	}
	return s.withSchedule(ctx, owner, ReviewResponsibilityViewOf(rec)), nil
}

func (s *Service) reviewRecord(ctx context.Context, claims *types.Claims, botID, id string) (*pb.ReviewResponsibility, string, error) {
	owner, err := s.reviewScope(ctx, claims, botID)
	if err != nil {
		return nil, "", err
	}
	rec, err := s.cfg.Reviews.GetResponsibility(ctx, owner, botID, id)
	return rec, owner, err
}

// CreateReviewResponsibility stores a new SHADOW responsibility under a server-chosen ID and the caller as owner.
func (s *Service) CreateReviewResponsibility(ctx context.Context, claims *types.Claims, botID string, in ReviewResponsibilityInput) (ReviewResponsibilityView, error) {
	owner, err := s.reviewScope(ctx, claims, botID)
	if err != nil {
		return ReviewResponsibilityView{}, err
	}
	rec := &pb.ReviewResponsibility{
		Id: reviewIDPrefix + strings.ToLower(rand.Text()), Owner: owner, BotId: botID,
		AuthorInclude: in.AuthorInclude, AuthorExclude: in.AuthorExclude, RequiredChecks: in.RequiredChecks,
		Mode: pb.ReviewMode_REVIEW_MODE_SHADOW, StackPolicy: pb.ReviewStackPolicy_REVIEW_STACK_POLICY_BASE_MERGED,
	}
	if rec.Repositories, err = normaliseRepositories(in.Repositories); err != nil {
		return ReviewResponsibilityView{}, err
	}
	if rec.OwnAuthorRepositories, err = normaliseOwnAuthorRepositories(in.OwnAuthorRepositories, rec.Repositories); err != nil {
		return ReviewResponsibilityView{}, err
	}
	if err = s.pinProfile(rec, in.ProfileSkill); err != nil {
		return ReviewResponsibilityView{}, err
	}
	if rec.QuietPeriod, err = parseReviewDuration("quiet_period", cmp.Or(in.QuietPeriod, DefaultReviewQuietPeriod.String()), 0); err != nil {
		return ReviewResponsibilityView{}, err
	}
	if rec.FollowUpTimeout, err = parseReviewDuration("follow_up_timeout", cmp.Or(in.FollowUpTimeout, DefaultReviewFollowUpTimeout.String()), MinReviewFollowUpTimeout); err != nil {
		return ReviewResponsibilityView{}, err
	}
	if in.StackPolicy != "" {
		if rec.StackPolicy, err = parseStackPolicy(in.StackPolicy); err != nil {
			return ReviewResponsibilityView{}, err
		}
	}
	rec.SlicePolicy = slicePolicyOf(in.SlicePolicy)
	spec := ReviewScheduleSpec{Cadence: cmp.Or(strings.TrimSpace(in.Schedule), DefaultReviewDiscoverySchedule), Rules: in.RulesPaths}
	if len(spec.Rules) == 0 {
		return ReviewResponsibilityView{}, fmt.Errorf("%w: rules_paths needs at least one repository rules path", ErrInvalid)
	}
	// Everything the schedule needs is checked before the first write, so only an outage can separate the two.
	if err = s.cfg.Reviews.CheckSchedule(spec); err != nil {
		return ReviewResponsibilityView{}, err
	}
	saved, err := s.cfg.Reviews.SaveResponsibility(ctx, rec)
	if err != nil {
		return ReviewResponsibilityView{}, err
	}
	s.audit(claims, "review:create", saved.Id, botID)
	if err = s.cfg.Reviews.ReconcileSchedule(ctx, saved, spec); err != nil {
		return ReviewResponsibilityView{}, fmt.Errorf("review responsibility %s was saved but its schedule was not written, so it is idle until you PATCH it again with its rules_paths: %w", saved.Id, err)
	}
	return s.withSchedule(ctx, owner, ReviewResponsibilityViewOf(saved)), nil
}

// UpdateReviewResponsibility applies a partial edit at the revision the caller read; mode changes go through SetReviewMode.
func (s *Service) UpdateReviewResponsibility(ctx context.Context, claims *types.Claims, botID, id string, body ReviewResponsibilityPatch) (ReviewResponsibilityView, error) {
	current, owner, err := s.reviewRecord(ctx, claims, botID, id)
	if err != nil {
		return ReviewResponsibilityView{}, err
	}
	if body.Revision == nil || *body.Revision != current.Revision {
		return ReviewResponsibilityView{}, fmt.Errorf("%w: review responsibility changed; reload before saving", ErrConflict)
	}
	spec := ReviewScheduleSpec{}
	if body.Schedule != nil {
		spec.Cadence = strings.TrimSpace(*body.Schedule)
	}
	if body.RulesPaths != nil {
		spec.Rules = *body.RulesPaths
	}
	if err = s.cfg.Reviews.CheckSchedule(spec); err != nil {
		return ReviewResponsibilityView{}, err
	}
	next := proto.Clone(current).(*pb.ReviewResponsibility)
	if err = applyReviewPatch(next, body); err != nil {
		return ReviewResponsibilityView{}, err
	}
	if body.ProfileSkill != nil {
		if err = s.pinProfile(next, *body.ProfileSkill); err != nil {
			return ReviewResponsibilityView{}, err
		}
	}
	saved, err := s.cfg.Reviews.SaveResponsibility(ctx, next)
	if err != nil {
		return ReviewResponsibilityView{}, err
	}
	s.audit(claims, "review:update", id, botID)
	return s.reconciled(ctx, owner, saved, spec)
}

// reconciled brings the schedule in step with a saved responsibility; the record is already committed, so a failure names the repair.
func (s *Service) reconciled(ctx context.Context, owner string, saved *pb.ReviewResponsibility, spec ReviewScheduleSpec) (ReviewResponsibilityView, error) {
	if err := s.cfg.Reviews.ReconcileSchedule(ctx, saved, spec); err != nil {
		return ReviewResponsibilityView{}, fmt.Errorf("review responsibility %s was saved at revision %d but its schedule was not updated; reload and PATCH it again to repair the schedule: %w", saved.Id, saved.Revision, err)
	}
	return s.withSchedule(ctx, owner, ReviewResponsibilityViewOf(saved)), nil
}

func applyReviewPatch(next *pb.ReviewResponsibility, body ReviewResponsibilityPatch) (err error) {
	if body.Repositories != nil {
		if next.Repositories, err = normaliseRepositories(*body.Repositories); err != nil {
			return err
		}
	}
	if body.OwnAuthorRepositories != nil {
		next.OwnAuthorRepositories = *body.OwnAuthorRepositories
	}
	if next.OwnAuthorRepositories, err = normaliseOwnAuthorRepositories(next.OwnAuthorRepositories, next.Repositories); err != nil {
		return err
	}
	if body.AuthorInclude != nil {
		next.AuthorInclude = *body.AuthorInclude
	}
	if body.AuthorExclude != nil {
		next.AuthorExclude = *body.AuthorExclude
	}
	if body.RequiredChecks != nil {
		next.RequiredChecks = *body.RequiredChecks
	}
	if body.QuietPeriod != nil {
		if next.QuietPeriod, err = parseReviewDuration("quiet_period", *body.QuietPeriod, 0); err != nil {
			return err
		}
	}
	if body.FollowUpTimeout != nil {
		if next.FollowUpTimeout, err = parseReviewDuration("follow_up_timeout", *body.FollowUpTimeout, MinReviewFollowUpTimeout); err != nil {
			return err
		}
	}
	if body.StackPolicy != nil {
		if next.StackPolicy, err = parseStackPolicy(*body.StackPolicy); err != nil {
			return err
		}
	}
	if body.SlicePolicy != nil {
		next.SlicePolicy = slicePolicyOf(body.SlicePolicy)
	}
	return nil
}

// DeleteReviewResponsibility retires a responsibility at the revision the caller read.
func (s *Service) DeleteReviewResponsibility(ctx context.Context, claims *types.Claims, botID, id string, revision *uint64) error {
	current, owner, err := s.reviewRecord(ctx, claims, botID, id)
	if err != nil {
		return err
	}
	if revision == nil || *revision != current.Revision {
		return fmt.Errorf("%w: review responsibility changed or no revision given; reload before deleting", ErrConflict)
	}
	// DECISION: the schedule goes first, so a failure leaves a visible idle responsibility to retry and never an orphan schedule.
	if err = s.cfg.Reviews.RemoveSchedule(ctx, owner, botID, id); err != nil {
		return err
	}
	if err = s.cfg.Reviews.DeleteResponsibility(ctx, owner, botID, id, *revision); err != nil {
		return err
	}
	s.audit(claims, "review:delete", id, botID)
	return nil
}

// SetReviewMode records a cutover or rollback with its actor, time and reason, and changes nothing else.
func (s *Service) SetReviewMode(ctx context.Context, claims *types.Claims, botID, id string, body ReviewModeChange) (ReviewResponsibilityView, error) {
	current, owner, err := s.reviewRecord(ctx, claims, botID, id)
	if err != nil {
		return ReviewResponsibilityView{}, err
	}
	if body.Revision == nil || *body.Revision != current.Revision {
		return ReviewResponsibilityView{}, fmt.Errorf("%w: review responsibility changed; reload before switching mode", ErrConflict)
	}
	mode, ok := parseEnum(pb.ReviewMode_value, reviewModePrefix, body.Mode)
	if !ok {
		return ReviewResponsibilityView{}, fmt.Errorf("%w: mode must be shadow or active", ErrInvalid)
	}
	if pb.ReviewMode(mode) == current.Mode {
		return ReviewResponsibilityView{}, fmt.Errorf("%w: responsibility is already in %s mode", ErrInvalid, body.Mode)
	}
	reason := strings.TrimSpace(body.Reason)
	if reason == "" || len(reason) > MaxReviewReasonBytes || strings.ContainsFunc(reason, unicode.IsControl) {
		return ReviewResponsibilityView{}, fmt.Errorf("%w: reason is required, plain text, at most %d bytes", ErrInvalid, MaxReviewReasonBytes)
	}
	next := proto.Clone(current).(*pb.ReviewResponsibility)
	next.Mode, next.ModeChangedBy, next.ModeChangedAt, next.ModeReason = pb.ReviewMode(mode), owner, timestamppb.New(s.now()), reason
	saved, err := s.cfg.Reviews.SaveResponsibility(ctx, next)
	if err != nil {
		return ReviewResponsibilityView{}, err
	}
	s.audit(claims, "review:mode", id, enumName(saved.Mode.String(), reviewModePrefix))
	return s.reconciled(ctx, owner, saved, ReviewScheduleSpec{})
}

// pinProfile requires the skill to be installed and pins the version the registry resolves now.
func (s *Service) pinProfile(rec *pb.ReviewResponsibility, name string) error {
	if s.cfg.ReviewSkills == nil {
		return ErrUnavailable
	}
	name = strings.TrimSpace(name)
	version, ok, err := s.cfg.ReviewSkills.ProfileVersion(name)
	if err != nil {
		return err
	}
	if name == "" || !ok {
		return fmt.Errorf("%w: profile skill %q is not installed", ErrInvalid, name)
	}
	rec.ProfileSkill, rec.ProfileVersion = name, version
	return nil
}

// normaliseRepositories lowercases, sorts and de-duplicates exact owner/name entries checked by the node's GitHub scope validator.
func normaliseRepositories(repos []string) ([]string, error) {
	out := make([]string, 0, len(repos))
	for _, repo := range repos {
		out = append(out, strings.ToLower(strings.TrimSpace(repo)))
	}
	slices.Sort(out)
	out = slices.Compact(out)
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: at least one repository is required", ErrInvalid)
	}
	for _, repo := range out {
		if strings.Contains(repo, "*") || (config.GitHubConfig{Include: []string{repo}}).Validate() != nil {
			return nil, fmt.Errorf("%w: repository %q must be an exact owner/name", ErrInvalid, repo)
		}
	}
	return out, nil
}

func normaliseOwnAuthorRepositories(repos, allowed []string) ([]string, error) {
	if len(repos) == 0 {
		return nil, nil
	}
	out, err := normaliseRepositories(repos)
	if err != nil {
		return nil, fmt.Errorf("own_author_repositories: %w", err)
	}
	for _, repo := range out {
		if !slices.Contains(allowed, repo) {
			return nil, fmt.Errorf("%w: own_author_repositories entry %q must also be in repositories", ErrInvalid, repo)
		}
	}
	return out, nil
}

func parseReviewDuration(field, raw string, minimum time.Duration) (*durationpb.Duration, error) {
	d, err := time.ParseDuration(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: %s must be a duration such as 15m", ErrInvalid, field)
	}
	if d < minimum || d > MaxReviewDuration {
		return nil, fmt.Errorf("%w: %s must be between %s and %s", ErrInvalid, field, minimum, MaxReviewDuration)
	}
	return durationpb.New(d), nil
}

func parseStackPolicy(raw string) (pb.ReviewStackPolicy, error) {
	v, ok := parseEnum(pb.ReviewStackPolicy_value, reviewStackPrefix, raw)
	if !ok {
		return 0, fmt.Errorf("%w: stack_policy must be base_merged or base_merged_or_reviewed", ErrInvalid)
	}
	return pb.ReviewStackPolicy(v), nil
}

func slicePolicyOf(v *ReviewSlicePolicyView) *pb.ReviewSlicePolicy {
	if v == nil {
		return &pb.ReviewSlicePolicy{}
	}
	return &pb.ReviewSlicePolicy{MaxFilesPerSlice: v.MaxFilesPerSlice, Perspectives: v.Perspectives}
}
