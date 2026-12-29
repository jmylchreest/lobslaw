package hearth

import (
	"fmt"

	"github.com/jmylchreest/lobslaw/pkg/types"
)

func reportForChat(w *workspace, bot string, ref types.ReportReference) (*Artifact, Version, error) {
	if w == nil || bot == "" || ref.Version < 1 {
		return nil, Version{}, errNotFound
	}
	artifact := w.Artifacts[ref.ID]
	if artifact == nil || artifact.Bot != bot {
		return nil, Version{}, errNotFound
	}
	for _, v := range artifact.Versions {
		if v.Number == ref.Version {
			return artifact, v, nil
		}
	}
	return nil, Version{}, errNotFound
}

// ChatReport returns bounded report text from the signed-in owner's workspace
// and only for a conversation with that report's author.
func (s *Service) ChatReport(owner, bot string, ref types.ReportReference) (string, error) {
	if s.replica != nil && !s.loaded.Load() {
		return "", errNotFound
	}
	s.mu.Lock()
	w := s.state[owner]
	s.mu.Unlock()
	artifact, v, err := reportForChat(w, bot, ref)
	if err != nil {
		return "", err
	}
	if v.LocalOnly {
		return "", ErrLocalOnlyChat
	}
	if j := w.Jobs[v.Job]; j != nil && j.IsLocalOnly() {
		return "", ErrLocalOnlyChat
	}
	const bodyLimit = 16 << 10
	text := trimBytes(v.Text, bodyLimit)
	if len(v.Text) > bodyLimit {
		text += "\n\n[Report excerpt ends here.]"
	}
	return fmt.Sprintf("%s (version %d)\n\n%s", trimBytes(artifact.Title, chatTitleBytes), v.Number, text), nil
}
