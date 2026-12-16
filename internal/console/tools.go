package console

import (
	"context"

	"github.com/jmylchreest/lobslaw/pkg/types"
)

type ToolCatalogue interface {
	List() []ToolInfo
}

// ToolKindProseSkill marks a catalogue entry that is an installed prose skill; an empty kind is an executable tool.
const ToolKindProseSkill = "prose_skill"

// ToolInfo is the wire shape for one selectable tool or prose skill.
type ToolInfo struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Kind        string `json:"kind,omitempty"`
}

func (s *Service) Tools(ctx context.Context, claims *types.Claims) ([]ToolInfo, error) {
	if _, err := caller(ctx, claims); err != nil {
		return nil, err
	}
	if s.cfg.Tools == nil {
		return nil, ErrUnavailable
	}
	rows := s.cfg.Tools.List()
	if rows == nil {
		rows = []ToolInfo{}
	}
	return rows, nil
}
