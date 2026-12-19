package readiness

import (
	"errors"
	"strings"
	"time"

	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// Policy is the evaluator's view of a responsibility; it carries no node wiring.
type Policy struct {
	ReviewerLogin         string
	QuietPeriod           time.Duration
	FollowUpTimeout       time.Duration
	RequiredChecks        []string
	StackPolicy           lobslawv1.ReviewStackPolicy
	AuthorInclude         []string
	AuthorExclude         []string
	OwnAuthorRepositories []string
}

// PolicyOf derives a policy from a responsibility and the reviewer's GitHub login.
func PolicyOf(r *lobslawv1.ReviewResponsibility, reviewerLogin string) (Policy, error) {
	if r == nil {
		return Policy{}, errors.New("readiness: responsibility required")
	}
	if reviewerLogin == "" {
		return Policy{}, errors.New("readiness: reviewer login required")
	}
	return Policy{
		ReviewerLogin:         reviewerLogin,
		QuietPeriod:           r.GetQuietPeriod().AsDuration(),
		FollowUpTimeout:       r.GetFollowUpTimeout().AsDuration(),
		RequiredChecks:        r.GetRequiredChecks(),
		StackPolicy:           r.GetStackPolicy(),
		AuthorInclude:         r.GetAuthorInclude(),
		AuthorExclude:         r.GetAuthorExclude(),
		OwnAuthorRepositories: r.GetOwnAuthorRepositories(),
	}, nil
}

// AuthorAllowed applies the include and exclude filters case-insensitively; exclusion wins and an empty include admits all.
func (p Policy) AuthorAllowed(login string) bool {
	if login == "" || containsFold(p.AuthorExclude, login) {
		return false
	}
	return len(p.AuthorInclude) == 0 || containsFold(p.AuthorInclude, login)
}

func containsFold(list []string, s string) bool {
	for _, v := range list {
		if strings.EqualFold(v, s) {
			return true
		}
	}
	return false
}
