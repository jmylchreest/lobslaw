package gateway

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/jmylchreest/lobslaw/internal/gateway/ui"
)

type capabilityFlags struct {
	Supported  bool `json:"supported"`
	Enabled    bool `json:"enabled"`
	Authorised bool `json:"authorised"`
	Configured bool `json:"configured"`
	Available  bool `json:"available"`
}

type capabilitiesResponse struct {
	Compute      capabilityFlags `json:"compute"`
	ComputeTeams capabilityFlags `json:"compute-teams"`
	UIWeb        capabilityFlags `json:"ui-web"`
	Hearth       bool            `json:"hearth,omitempty"`
}

func (s *Server) handleCapabilities(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	authn, err := s.authenticateRequest(r)
	if err != nil {
		s.jsonErr(w, http.StatusUnauthorized, err.Error())
		return
	}

	uiOn := s.cfg.UIWebEnabled || s.consoleEnabled()
	if s.cfg.RemoteConsole != nil {
		out, err := s.remoteCapabilities(r.Context(), authn.Claims)
		s.mu.Lock()
		if err != nil {
			if s.remoteCaps == nil {
				s.mu.Unlock()
				s.jsonErr(w, http.StatusServiceUnavailable, "console backend unavailable; capability discovery has not completed")
				return
			}
			if s.remoteCaps != nil {
				out = *s.remoteCaps
			}
			out.Compute.Available, out.ComputeTeams.Available = false, false
		} else {
			cached := out
			s.remoteCaps = &cached
		}
		s.mu.Unlock()
		out.UIWeb = capabilityFlags{Supported: ui.Supported, Enabled: uiOn, Authorised: uiOn, Configured: uiOn, Available: s.consoleEnabled()}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
		return
	}
	out := s.localCapabilities(r.Context())
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

// computeAvailability is implemented by remote runners. Local agents
// omit it and are treated as available whenever the runner is non-nil.
type computeAvailability interface {
	Available(context.Context) bool
}

func (s *Server) computeAvailable(ctx context.Context) bool {
	if s.runner == nil {
		return false
	}
	if p, ok := s.runner.(computeAvailability); ok {
		return p.Available(ctx)
	}
	return true
}

func (s *Server) teamsReady() bool {
	return s.cfg.TeamsReady == nil || s.cfg.TeamsReady()
}

func (s *Server) localCapabilities(ctx context.Context) capabilitiesResponse {
	computeOn := s.runner != nil
	teamsOn := s.cfg.Bots != nil
	uiOn := s.cfg.UIWebEnabled || s.consoleEnabled()
	return capabilitiesResponse{
		Hearth: s.cfg.Hearth != nil && s.teamsReady(),
		Compute: capabilityFlags{
			Supported:  true,
			Enabled:    computeOn,
			Authorised: true,
			Configured: computeOn,
			Available:  s.computeAvailable(ctx),
		},
		ComputeTeams: capabilityFlags{
			Supported:  true,
			Enabled:    teamsOn,
			Authorised: teamsOn,
			Configured: teamsOn,
			Available:  teamsOn && s.teamsReady(),
		},
		UIWeb: capabilityFlags{
			Supported:  ui.Supported,
			Enabled:    uiOn,
			Authorised: uiOn,
			Configured: uiOn,
			Available:  s.consoleEnabled(),
		},
	}
}
