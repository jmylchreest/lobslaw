package gateway

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/jmylchreest/lobslaw/internal/bots"
	"github.com/jmylchreest/lobslaw/internal/console"
)

// ReviewStore and ReviewSkills are what the REST layer needs for review responsibilities.
type (
	ReviewStore  = console.ReviewStore
	ReviewSkills = console.ReviewSkills
)

const (
	reviewSegment          = "review-responsibilities"
	reviewModeSegment      = "mode"
	reviewDecisionsSegment = "decisions"
	reviewHistorySegment   = "mode-history"
	// reviewRouteDepth is bot, collection, id and a trailing member.
	reviewRouteDepth = 4
)

// reviewRoute splits {bot}/review-responsibilities[/{id}[/mode]] and reports whether rest names that family.
func reviewRoute(rest string) (botID string, tail []string, ok bool) {
	parts := strings.SplitN(rest, "/", reviewRouteDepth+1)
	if len(parts) < 2 || parts[1] != reviewSegment {
		return "", nil, false
	}
	return parts[0], parts[2:], true
}

// handleBotReviews serves /v1/bots/{id}/review-responsibilities[/{rid}[/mode|/decisions|/mode-history]]; the bot is already owner-checked.
func (s *Server) handleBotReviews(w http.ResponseWriter, r *http.Request, botID string, tail []string) {
	if s.cfg.Reviews == nil {
		s.jsonErr(w, http.StatusServiceUnavailable, "this node does not host review state")
		return
	}
	switch {
	case len(tail) == 0:
		s.handleReviewCollection(w, r, botID)
	case len(tail) == 1 && tail[0] != "":
		s.handleReviewItem(w, r, botID, tail[0])
	case len(tail) == 2 && tail[0] != "" && tail[1] == reviewModeSegment:
		s.handleReviewMode(w, r, botID, tail[0])
	case len(tail) == 2 && tail[0] != "" && tail[1] == reviewDecisionsSegment:
		s.handleReviewDecisions(w, r, botID, tail[0])
	case len(tail) == 2 && tail[0] != "" && tail[1] == reviewHistorySegment:
		s.handleReviewModeHistory(w, r, botID, tail[0])
	default:
		s.jsonErr(w, http.StatusNotFound, "no such review responsibility route")
	}
}

func (s *Server) handleReviewCollection(w http.ResponseWriter, r *http.Request, botID string) {
	claims := s.consoleClaims(r)
	switch r.Method {
	case http.MethodGet:
		rows, err := s.consoleOperations().ReviewResponsibilities(r.Context(), claims, botID)
		if err != nil {
			s.reviewError(w, err)
			return
		}
		respondJSON(w, http.StatusOK, map[string]any{"bot": botID, "responsibilities": rows})
	case http.MethodPost:
		var body console.ReviewResponsibilityInput
		if !s.decodeConsoleJSON(w, r, &body) {
			return
		}
		row, err := s.consoleOperations().CreateReviewResponsibility(r.Context(), claims, botID, body)
		if err != nil {
			s.reviewError(w, err)
			return
		}
		respondJSON(w, http.StatusCreated, row)
	default:
		s.jsonErr(w, http.StatusMethodNotAllowed, "GET or POST")
	}
}

func (s *Server) handleReviewItem(w http.ResponseWriter, r *http.Request, botID, id string) {
	claims := s.consoleClaims(r)
	switch r.Method {
	case http.MethodGet:
		row, err := s.consoleOperations().ReviewResponsibility(r.Context(), claims, botID, id)
		if err != nil {
			s.reviewError(w, err)
			return
		}
		respondJSON(w, http.StatusOK, row)
	case http.MethodPatch:
		var body console.ReviewResponsibilityPatch
		if !s.decodeConsoleJSON(w, r, &body) {
			return
		}
		row, err := s.consoleOperations().UpdateReviewResponsibility(r.Context(), claims, botID, id, body)
		if err != nil {
			s.reviewError(w, err)
			return
		}
		respondJSON(w, http.StatusOK, row)
	case http.MethodDelete:
		revision, err := strconv.ParseUint(r.URL.Query().Get("revision"), 10, 64)
		if err != nil {
			s.jsonErr(w, http.StatusBadRequest, "revision query parameter is required")
			return
		}
		if err := s.consoleOperations().DeleteReviewResponsibility(r.Context(), claims, botID, id, &revision); err != nil {
			s.reviewError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		s.jsonErr(w, http.StatusMethodNotAllowed, "GET, PATCH or DELETE")
	}
}

func (s *Server) handleReviewMode(w http.ResponseWriter, r *http.Request, botID, id string) {
	if r.Method != http.MethodPost {
		s.jsonErr(w, http.StatusMethodNotAllowed, "POST")
		return
	}
	var body console.ReviewModeChange
	if !s.decodeConsoleJSON(w, r, &body) {
		return
	}
	row, err := s.consoleOperations().SetReviewMode(r.Context(), s.consoleClaims(r), botID, id, body)
	if err != nil {
		s.reviewError(w, err)
		return
	}
	respondJSON(w, http.StatusOK, row)
}

// handleReviewDecisions serves the read-only decision log; the bot is owner-checked and the store binds the owner again.
func (s *Server) handleReviewDecisions(w http.ResponseWriter, r *http.Request, botID, id string) {
	if r.Method != http.MethodGet {
		s.jsonErr(w, http.StatusMethodNotAllowed, "GET")
		return
	}
	rows, err := s.consoleOperations().ReviewDecisions(r.Context(), s.consoleClaims(r), botID, id)
	if err != nil {
		s.reviewError(w, err)
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"bot": botID, "responsibility": id, "decisions": rows})
}

// handleReviewModeHistory serves the read-only mode history; the bot is owner-checked and the store binds the owner again.
func (s *Server) handleReviewModeHistory(w http.ResponseWriter, r *http.Request, botID, id string) {
	if r.Method != http.MethodGet {
		s.jsonErr(w, http.StatusMethodNotAllowed, "GET")
		return
	}
	rows, err := s.consoleOperations().ReviewModeHistory(r.Context(), s.consoleClaims(r), botID, id)
	if err != nil {
		s.reviewError(w, err)
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"bot": botID, "responsibility": id, "history": rows})
}

// reviewError maps a console error to its status; anything unrecognised is a server fault, never a retry hint.
func (s *Server) reviewError(w http.ResponseWriter, err error) {
	fallback := http.StatusInternalServerError
	if errors.Is(err, bots.ErrNotFound) {
		fallback = http.StatusNotFound
	}
	s.consoleOperationError(w, err, fallback)
}
