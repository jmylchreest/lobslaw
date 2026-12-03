package hearth

import (
	"errors"
	"net/http"
	"regexp"
	"strings"
)

var skillDraftName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

const maxSkillDraftBytes = 8000

func (s *Service) saveSkill(w http.ResponseWriter, r *http.Request, owner, id string) {
	if s.opts.ProposeSkill == nil {
		respond(w, http.StatusServiceUnavailable, map[string]string{"error": "Skill drafts require self-learning on this node"})
		return
	}
	var in struct{ Name, Steps string }
	if err := decode(w, r, &in); err != nil {
		result(w, nil, err)
		return
	}
	in.Steps = strings.TrimSpace(in.Steps)
	if !skillDraftName.MatchString(in.Name) || in.Steps == "" || len(in.Steps) > maxSkillDraftBytes {
		result(w, nil, errors.New("enter a lowercase skill name and up to 8,000 UTF-8 bytes of reusable instructions"))
		return
	}
	s.mu.Lock()
	account := s.state[owner]
	var job *Job
	if account != nil {
		job = account.Jobs[id]
	}
	s.mu.Unlock()
	if job == nil || job.State != "delivered" {
		result(w, nil, errNotFound)
		return
	}
	if err := s.validateJob(r.Context(), owner, job.JobInput); err != nil {
		result(w, nil, err)
		return
	}
	skill, err := s.opts.ProposeSkill(r.Context(), job.Bot, in.Name, in.Steps)
	result(w, map[string]string{"id": skill, "reviewPath": "/learned"}, err)
}
