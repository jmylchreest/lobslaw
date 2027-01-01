package gateway

import (
	"errors"
	"net/http"

	"github.com/jmylchreest/lobslaw/internal/console"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// RoutineAPI lists the scheduled work a principal owns. Implemented by
// the node over the replicated scheduler store.
//
// A gateway-local interface for the same reason as BotAPI: the gateway
// should not import the scheduler to render a list.
type RoutineAPI = console.RoutineAPI
type MemoryAPI = console.MemoryAPI
type MemoryRecordView = console.MemoryRecordView

// handleBotRoutines serves GET /v1/bots/{id}/routines.
//
// Scoped by the bot's principal rather than by a query parameter, so
// one bot's routines cannot be listed by asking for another's.
func (s *Server) handleBotRoutines(w http.ResponseWriter, r *http.Request, botID string) {
	if r.Method == http.MethodPut || r.Method == http.MethodDelete {
		if !authenticatedUploadClaims(s.consoleClaims(r)) {
			s.jsonErr(w, http.StatusUnauthorized, "sign in to manage routines")
			return
		}
		var body struct {
			ID string `json:"id"`
			console.RoutineEdit
		}
		if !s.decodeConsoleJSON(w, r, &body) {
			return
		}
		if !chatRequestID.MatchString(body.ID) {
			s.jsonErr(w, http.StatusBadRequest, "choose a routine")
			return
		}
		if err := s.consoleOperations().EditRoutine(r.Context(), s.consoleClaims(r), botID, body.ID, body.RoutineEdit, r.Method == http.MethodDelete); err != nil {
			s.log.Warn("change routine failed", "err", err)
			status := http.StatusServiceUnavailable
			switch {
			case errors.Is(err, console.ErrForbidden):
				status = http.StatusForbidden
			case errors.Is(err, console.ErrUnauthenticated):
				status = http.StatusUnauthorized
			case errors.Is(err, console.ErrInvalid):
				status = http.StatusBadRequest
			case errors.Is(err, console.ErrConflict):
				status = http.StatusConflict
			}
			s.jsonErr(w, status, "Could not change this schedule. Check the job, hob and timing, then try again.")
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method == http.MethodPatch {
		s.setBotRoutineEnabled(w, r, botID)
		return
	}
	if r.Method != http.MethodGet {
		s.jsonErr(w, http.StatusMethodNotAllowed, "GET, PATCH, PUT or DELETE required")
		return
	}
	if s.cfg.Routines == nil {
		s.jsonErr(w, http.StatusServiceUnavailable, "this node does not run the scheduler")
		return
	}
	rows, err := s.consoleOperations().Routines(r.Context(), s.consoleClaims(r), botID)
	if err != nil {
		s.consoleOperationError(w, err, http.StatusInternalServerError)
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"routines": rows})
}

func (s *Server) setBotRoutineEnabled(w http.ResponseWriter, r *http.Request, botID string) {
	claims := s.consoleClaims(r)
	if !authenticatedUploadClaims(claims) {
		s.jsonErr(w, http.StatusUnauthorized, "sign in to manage routines")
		return
	}
	var body struct {
		ID      string `json:"id"`
		Enabled *bool  `json:"enabled"`
	}
	if !s.decodeConsoleJSON(w, r, &body) {
		return
	}
	if !chatRequestID.MatchString(body.ID) || body.Enabled == nil {
		s.jsonErr(w, http.StatusBadRequest, "routine id and enabled are required")
		return
	}
	if err := s.consoleOperations().SetRoutineEnabled(r.Context(), claims, botID, body.ID, *body.Enabled); err != nil {
		s.consoleOperationError(w, err, http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleBotMemory serves GET /v1/bots/{id}/memory.
func (s *Server) handleBotMemory(w http.ResponseWriter, r *http.Request, botID string) {
	if r.Method == http.MethodPatch || r.Method == http.MethodDelete {
		var body struct {
			ID   string  `json:"id"`
			Text *string `json:"text"`
		}
		if r.Method == http.MethodDelete {
			body.ID = r.URL.Query().Get("id")
		} else if !s.decodeConsoleJSON(w, r, &body) {
			return
		}
		if !chatRequestID.MatchString(body.ID) || (r.Method == http.MethodPatch && body.Text == nil) || (r.Method == http.MethodDelete && body.Text != nil) {
			s.jsonErr(w, http.StatusBadRequest, "choose a memory and enter a fact to save")
			return
		}
		if err := s.consoleOperations().ChangeMemory(r.Context(), s.consoleClaims(r), botID, body.ID, body.Text); err != nil {
			if errors.Is(err, types.ErrNotFound) {
				s.jsonErr(w, http.StatusNotFound, "that memory is no longer saved")
				return
			}
			s.consoleOperationError(w, err, http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodGet {
		s.jsonErr(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	if s.cfg.Memory == nil {
		s.jsonErr(w, http.StatusServiceUnavailable, "this node hosts no memory state")
		return
	}
	rows, total, err := s.consoleOperations().Memory(r.Context(), s.consoleClaims(r), botID)
	if err != nil {
		s.consoleOperationError(w, err, http.StatusInternalServerError)
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"records": rows, "total": total})
}
