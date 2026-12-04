package gateway

import (
	"context"
	"net/http"
	"strings"

	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// GitHubAccount manages only the authenticated human's own connection.
type GitHubAccount func(context.Context, *types.Claims, string) (any, error)

func (s *Server) handleGitHub(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if s.cfg.GitHub == nil {
		s.jsonErr(w, http.StatusNotFound, "GitHub connection is unavailable")
		return
	}
	authn, ok := s.authenticateTaskOwner(w, r)
	if !ok {
		return
	}
	id, _ := turn.IdentityFrom(r.Context())
	if id.BotID != "" || id.Principal.IsBot() || id.Shared || strings.HasPrefix(authn.Claims.UserID, identity.KindBot+":") {
		s.jsonErr(w, http.StatusForbidden, "GitHub account setup requires a private human session")
		return
	}
	operation := "status"
	switch r.Method {
	case http.MethodGet:
	case http.MethodPost:
		operation = "connect"
	case http.MethodDelete:
		operation = "disconnect"
	default:
		s.jsonErr(w, http.StatusMethodNotAllowed, "GET, POST or DELETE required")
		return
	}
	out, err := s.cfg.GitHub(r.Context(), authn.Claims, operation)
	if err != nil {
		s.consoleOperationError(w, err, http.StatusServiceUnavailable)
		return
	}
	if operation == "disconnect" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	respondJSON(w, http.StatusOK, out)
}
