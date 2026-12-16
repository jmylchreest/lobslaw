package readiness

import (
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jmylchreest/lobslaw/internal/github"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/promptguard"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// Plan bounds and vocabulary.
const (
	PlanVersion          = 1
	DefaultFilesPerSlice = 10
	DefaultPerspective   = "general"
	MaxPlanSlices        = 256
	MaxRulesPaths        = 64
	maxPlanBytes         = 512 << 10
	maxPlanPathBytes     = memory.MaxReviewPathBytes - 8
	sliceIDPrefix        = "s"
	sliceIDHashBytes     = 16
	sideHead             = "head"
	sideBase             = "base"
	sideRules            = "rules"
	statusRemoved        = "removed"
)

var (
	// ErrPlanIncomplete means the changed-file list is truncated, so no complete plan exists.
	ErrPlanIncomplete = errors.New("readiness: changed files are incomplete")
	// ErrPlanInvalid marks a plan that fails validation.
	ErrPlanInvalid = errors.New("readiness: invalid review plan")
	// ErrPlanUncoverable means a path changes under receipt redaction, so no stored receipt can prove it was read.
	ErrPlanUncoverable = errors.New("readiness: a planned path cannot be proven read")
)

// PlanKey is the identity a plan and every receipt for it are bound to.
type PlanKey struct {
	Owner   string `json:"owner"`
	BotID   string `json:"bot"`
	Repo    string `json:"repo"`
	PR      uint64 `json:"pr"`
	Head    string `json:"head"`
	Base    string `json:"base"`
	Skill   string `json:"skill"`
	Version string `json:"version"`
}

// Plan is one review slice: what one perspective must read, pinned to a head and base.
type Plan struct {
	Version     int      `json:"v"`
	SliceID     string   `json:"id"`
	Perspective string   `json:"perspective"`
	Attempt     uint32   `json:"attempt"`
	Group       uint32   `json:"group"`
	Revision    uint64   `json:"rev"`
	Key         PlanKey  `json:"key"`
	Head        []string `json:"head"`
	Base        []string `json:"base"`
	Rules       []string `json:"rules"`
}

// ReviewKey returns the store key the slice's receipt is bound to.
func (p Plan) ReviewKey() memory.ReviewKey {
	k := p.Key
	return memory.ReviewKey{Owner: k.Owner, BotID: k.BotID, Repository: k.Repo, PRNumber: k.PR, HeadSHA: k.Head, BaseSHA: k.Base, ProfileSkill: k.Skill, ProfileVersion: k.Version}
}

// PlanInput is everything PlanSlices derives slices from; the caller resolves the rules paths from the profile.
type PlanInput struct {
	Key            memory.ReviewKey
	Revision       uint64
	Attempt        uint32
	Slices         *lobslawv1.ReviewSlicePolicy
	Files          []github.ChangedFile
	FilesTruncated bool
	RulesPaths     []string
}

// CheckRulesPaths returns the sorted, de-duplicated rules paths when there is at least one and every path is plannable.
func CheckRulesPaths(paths []string) ([]string, error) {
	rules := slices.Clone(paths)
	slices.Sort(rules)
	rules = slices.Compact(rules)
	if len(rules) == 0 || len(rules) > MaxRulesPaths {
		return nil, planInvalid("between 1 and %d rules paths are required", MaxRulesPaths)
	}
	if err := plannable(sideRules, rules); err != nil {
		return nil, err
	}
	return rules, nil
}

// PlanSlices builds one slice per perspective per file group, deterministically; changed files that still exist are read at the head and removed files at the base.
func PlanSlices(in PlanInput) ([]Plan, error) { return planSlices(in, nil) }

// fit receives the actual plans, including their group and perspective, before a group is accepted.
func planSlices(in PlanInput, fit func(Plan) bool) ([]Plan, error) {
	if in.FilesTruncated || len(in.Files) > github.MaxChangedFiles {
		return nil, ErrPlanIncomplete
	}
	if len(in.RulesPaths) > MaxRulesPaths {
		return nil, planInvalid("more than %d rules paths", MaxRulesPaths)
	}
	rules := slices.Clone(in.RulesPaths)
	slices.Sort(rules)
	rules = slices.Compact(rules)
	headFiles, baseFiles := splitFiles(in.Files)
	if err := cmp.Or(plannable(sideHead, headFiles), plannable(sideBase, baseFiles), plannable(sideRules, rules)); err != nil {
		return nil, err
	}
	perspectives := slices.Clone(in.Slices.GetPerspectives())
	if len(perspectives) == 0 {
		perspectives = []string{DefaultPerspective}
	}
	slices.Sort(perspectives)
	perspectives = slices.Compact(perspectives)
	groups := fileGroups(headFiles, baseFiles, filesPerSlice(in.Slices))
	if len(groups)*len(perspectives) > MaxPlanSlices {
		return nil, planInvalid("more than %d slices", MaxPlanSlices)
	}
	key := in.Key
	pk := PlanKey{key.Owner, key.BotID, key.Repository, key.PRNumber, key.HeadSHA, key.BaseSHA, key.ProfileSkill, key.ProfileVersion}
	out := make([]Plan, 0, len(groups)*len(perspectives))
	for len(groups) > 0 {
		group := groups[0]
		var candidate []Plan
		for _, perspective := range perspectives {
			p := Plan{Version: PlanVersion, Perspective: perspective, Attempt: in.Attempt, Group: uint32(len(out) / len(perspectives)), Revision: in.Revision, Key: pk, Head: group.head, Base: group.base, Rules: rules}
			p.SliceID = p.computeID()
			if err := p.Validate(); err != nil {
				return nil, err
			}
			if fit != nil && !fit(p) {
				break
			}
			candidate = append(candidate, p)
		}
		if len(candidate) != len(perspectives) {
			size := len(group.head) + len(group.base)
			if size <= 1 {
				return nil, planInvalid("required paths and rules exceed the inbox body limit")
			}
			split := fileGroups(group.head, group.base, (size+1)/2)
			groups = append(split, groups[1:]...)
			continue
		}
		if len(out)+len(candidate) > MaxPlanSlices {
			return nil, planInvalid("more than %d slices", MaxPlanSlices)
		}
		out = append(out, candidate...)
		groups = groups[1:]
	}
	return out, nil
}

type fileGroup struct{ head, base []string }

func filesPerSlice(p *lobslawv1.ReviewSlicePolicy) int {
	n := int(p.GetMaxFilesPerSlice())
	if n == 0 {
		n = DefaultFilesPerSlice
	}
	return min(n, memory.MaxReviewPaths/2)
}

func splitFiles(files []github.ChangedFile) (head, base []string) {
	for _, f := range files {
		if f.Status == statusRemoved {
			base = append(base, f.Filename)
		} else {
			head = append(head, f.Filename)
		}
	}
	slices.Sort(head)
	slices.Sort(base)
	return slices.Compact(head), slices.Compact(base)
}

// fileGroups chunks head-side files then base-side files; with no files there is one empty group, so rules are still read.
func fileGroups(head, base []string, size int) []fileGroup {
	var groups []fileGroup
	for chunk := range slices.Chunk(head, size) {
		groups = append(groups, fileGroup{head: chunk})
	}
	for chunk := range slices.Chunk(base, size) {
		groups = append(groups, fileGroup{base: chunk})
	}
	if len(groups) == 0 {
		groups = []fileGroup{{}}
	}
	return groups
}

// computeID hashes the key, perspective, attempt, group and every path, and deliberately not the revision, so a config edit keeps earlier receipts.
func (p Plan) computeID() string {
	h := sha256.New()
	put := func(s string) {
		_ = binary.Write(h, binary.BigEndian, uint32(len(s)))
		_, _ = h.Write([]byte(s))
	}
	k := p.Key
	for _, s := range []string{k.Owner, k.BotID, k.Repo, k.Head, k.Base, k.Skill, k.Version, p.Perspective} {
		put(s)
	}
	_ = binary.Write(h, binary.BigEndian, []uint64{uint64(PlanVersion), k.PR, uint64(p.Attempt), uint64(p.Group)})
	for _, list := range [][]string{p.Head, p.Base, p.Rules} {
		put(fmt.Sprint(len(list)))
		for _, s := range list {
			put(s)
		}
	}
	return sliceIDPrefix + hex.EncodeToString(h.Sum(nil)[:sliceIDHashBytes])
}

func planInvalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrPlanInvalid, fmt.Sprintf(format, args...))
}

func validPlanPath(p string) bool {
	if p == "" || len(p) > maxPlanPathBytes || !utf8.ValidString(p) || strings.ContainsFunc(p, unicode.IsControl) || strings.HasPrefix(p, "/") {
		return false
	}
	for seg := range strings.SplitSeq(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// plannable names only the side of a refused path, and only its redacted form, since a changed filename can carry a credential.
func plannable(side string, paths []string) error {
	for _, p := range paths {
		if !validPlanPath(p) {
			return planInvalid("%s path %q", side, promptguard.Redact(p))
		}
		if !coverablePath(p) {
			return fmt.Errorf("%w: a %s path", ErrPlanUncoverable, side)
		}
	}
	return nil
}

// coverablePath is false when receipt redaction would alter the path or it already carries the marker, since stored receipts hold the redacted form.
func coverablePath(p string) bool {
	return !strings.Contains(p, promptguard.RedactedMarker) && promptguard.Redact(p) == p
}

// Validate checks every field and that the slice ID is the hash of the plan's own content.
func (p Plan) Validate() error {
	k := p.Key
	switch {
	case p.Version != PlanVersion:
		return planInvalid("version %d", p.Version)
	case p.Perspective == "" || len(p.Perspective) > memory.MaxReviewShortBytes || strings.ContainsFunc(p.Perspective, unicode.IsControl):
		return planInvalid("perspective")
	case k.PR == 0 || !strings.Contains(k.Repo, "/") || !isSHA(k.Head) || !isSHA(k.Base) || k.Owner == "" || k.BotID == "" || k.Skill == "" || k.Version == "":
		return planInvalid("key")
	case len(p.Rules) > MaxRulesPaths || len(p.Head)+len(p.Base) > memory.MaxReviewPaths/2:
		return planInvalid("too many paths")
	}
	for _, path := range slices.Concat(p.Head, p.Base, p.Rules) {
		if !validPlanPath(path) {
			return planInvalid("path %q", promptguard.Redact(path))
		}
	}
	if p.SliceID != p.computeID() {
		return planInvalid("slice id does not match the plan")
	}
	return nil
}

func isSHA(s string) bool {
	return len(s) == shaLength && strings.Trim(s, "0123456789abcdef") == ""
}

// Marshal encodes the plan compactly for an inbox item's trusted metadata.
func (p Plan) Marshal() ([]byte, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	return json.Marshal(p, json.Deterministic(true))
}

// ParsePlan decodes and validates a plan; duplicate names, unknown members and oversize input are refused.
func ParsePlan(data []byte) (Plan, error) {
	var p Plan
	if len(data) > maxPlanBytes {
		return Plan{}, planInvalid("plan over %d bytes", maxPlanBytes)
	}
	if err := json.Unmarshal(data, &p, json.RejectUnknownMembers(true), jsontext.AllowDuplicateNames(false)); err != nil {
		return Plan{}, planInvalid("decode: %v", err)
	}
	if err := p.Validate(); err != nil {
		return Plan{}, err
	}
	return p, nil
}
