package gateway

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/settings"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

const settingsPath = "/v1/settings"

// SettingsAdmin is what the REST layer needs to list and change settings.
type SettingsAdmin interface {
	List(ctx context.Context, claims *types.Claims) (settings.View, error)
	Set(ctx context.Context, claims *types.Claims, key string, value int64, revision uint64) (settings.Change, error)
	Clear(ctx context.Context, claims *types.Claims, key string, revision uint64) (settings.Change, error)
}

// settingsWrite is the PUT body; both fields are required, so absence is not read as zero.
type settingsWrite struct {
	Value    *int64  `json:"value"`
	Revision *uint64 `json:"revision"`
}

// handleSettings serves GET /v1/settings and PUT or DELETE /v1/settings/{key}.
func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	authn, err := s.authenticateRequest(r)
	if err != nil {
		s.jsonErr(w, http.StatusUnauthorized, err.Error())
		return
	}
	if err := s.checkCookieCSRF(r, authn); err != nil {
		s.jsonErr(w, http.StatusForbidden, err.Error())
		return
	}
	if s.cfg.Settings == nil {
		s.jsonErr(w, http.StatusServiceUnavailable, "this node does not host settings")
		return
	}
	key := strings.Trim(strings.TrimPrefix(r.URL.Path, settingsPath), "/")
	switch {
	case key == "" && r.Method == http.MethodGet:
		view, err := s.cfg.Settings.List(r.Context(), authn.Claims)
		if err != nil {
			s.settingsError(w, err)
			return
		}
		respondJSON(w, http.StatusOK, view)
	case key == "":
		s.jsonErr(w, http.StatusMethodNotAllowed, "GET")
	case r.Method == http.MethodPut:
		s.putSetting(w, r, authn.Claims, key)
	case r.Method == http.MethodDelete:
		s.deleteSetting(w, r, authn.Claims, key)
	default:
		s.jsonErr(w, http.StatusMethodNotAllowed, "PUT or DELETE")
	}
}

func (s *Server) putSetting(w http.ResponseWriter, r *http.Request, claims *types.Claims, key string) {
	var body settingsWrite
	if !s.decodeConsoleJSON(w, r, &body) {
		return
	}
	if body.Value == nil || body.Revision == nil {
		s.jsonErr(w, http.StatusBadRequest, "value and revision are both required")
		return
	}
	change, err := s.cfg.Settings.Set(r.Context(), claims, key, *body.Value, *body.Revision)
	if err != nil {
		s.settingsError(w, err)
		return
	}
	respondJSON(w, http.StatusOK, change)
}

func (s *Server) deleteSetting(w http.ResponseWriter, r *http.Request, claims *types.Claims, key string) {
	revision, err := strconv.ParseUint(r.URL.Query().Get("revision"), 10, 64)
	if err != nil {
		s.jsonErr(w, http.StatusBadRequest, "revision query parameter is required")
		return
	}
	change, err := s.cfg.Settings.Clear(r.Context(), claims, key, revision)
	if err != nil {
		s.settingsError(w, err)
		return
	}
	respondJSON(w, http.StatusOK, change)
}

// settingsError maps an admin error to a definite status; only an unready cluster is a retryable 503.
func (s *Server) settingsError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, settings.ErrUnauthenticated):
		s.jsonErr(w, http.StatusUnauthorized, err.Error())
	case errors.Is(err, settings.ErrForbidden):
		s.jsonErr(w, http.StatusForbidden, err.Error())
	case errors.Is(err, memory.ErrClaimConflict):
		s.jsonErr(w, http.StatusConflict, err.Error())
	case errors.Is(err, settings.ErrNoOverride):
		s.jsonErr(w, http.StatusNotFound, err.Error())
	case errors.Is(err, settings.ErrNotTier1), errors.Is(err, settings.ErrOutOfBounds):
		s.jsonErr(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, memory.ErrForwardRejected):
		s.jsonErr(w, http.StatusUnprocessableEntity, "the leader refused the change")
	case errors.Is(err, settings.ErrUnavailable):
		w.Header().Set("Retry-After", "2")
		s.jsonErr(w, http.StatusServiceUnavailable, "the cluster is not ready; try again shortly")
	case errors.Is(err, settings.ErrNotConfigured):
		s.jsonErr(w, http.StatusServiceUnavailable, "settings are not available on this node")
	default:
		s.log.Error("settings: request failed", "err", err)
		s.jsonErr(w, http.StatusInternalServerError, "settings request failed")
	}
}
