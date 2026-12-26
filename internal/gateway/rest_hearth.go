package gateway

import (
	"cmp"
	"context"
	"net/http"
	"slices"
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
	owner := canonicalUserPrincipal(authn.Claims.UserID)
	if r.Method == http.MethodGet && r.URL.Path == "/v1/hearth/routine-history" {
		api, ok := s.cfg.Hearth.(interface {
			RoutineHistory(context.Context, string) ([]types.RoutineHistory, error)
		})
		if !ok {
			s.jsonErr(w, http.StatusServiceUnavailable, "routine history is unavailable")
			return
		}
		rows, err := api.RoutineHistory(r.Context(), owner)
		if err == nil {
			var bots []types.RoutineHistory
			bots, err = s.consoleOperations().RoutineHistory(r.Context(), authn.Claims)
			rows = append(rows, bots...)
		}
		if err != nil {
			s.log.Warn("routine history read failed", "err", err)
			s.jsonErr(w, http.StatusServiceUnavailable, "routine history is unavailable")
			return
		}
		s.consoleOperations().ResolveRoutineTasks(r.Context(), owner, rows, s.cfg.TaskApprovals)
		slices.SortFunc(rows, func(a, b types.RoutineHistory) int { return cmp.Compare(a.Source+":"+a.ID, b.Source+":"+b.ID) })
		w.Header().Set("Cache-Control", "private, no-store")
		respondJSON(w, http.StatusOK, rows)
		return
	}
	s.cfg.Hearth.Serve(w, r, owner)
}
