package gateway

import (
	"context"
	"net/http"
	"time"

	"github.com/jmylchreest/lobslaw/internal/hearth"
	"github.com/jmylchreest/lobslaw/internal/notify"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type HearthWorkspace interface {
	Run(context.Context)
	Serve(http.ResponseWriter, *http.Request, string)
	Quiet(string, time.Time) bool
	Alerts(string, time.Time) []notify.Event
	ChatReport(owner, bot string, ref types.ReportReference) (string, error)
	ChatJob(owner, bot, job string) (string, error)
	NoteJobReply(owner, job string, reply hearth.JobReply) error
}

func (s *Server) handleHearth(w http.ResponseWriter, r *http.Request) {
	authn, ok := s.authenticateTaskOwner(w, r)
	if !ok {
		return
	}
	if !s.teamsReady() {
		s.jsonErr(w, http.StatusServiceUnavailable, "team services are not ready")
		return
	}
	s.cfg.Hearth.Serve(w, r, canonicalUserPrincipal(authn.Claims.UserID))
}
