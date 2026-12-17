package gateway

import (
	"net/http"
	"time"
)

// ConfigView is what the console is allowed to see of the node's
// configuration.
//
// An ALLOWLIST, assembled field by field at the wiring site, rather
// than a marshalled Config with redactions applied. The difference
// matters: with a denylist you leak whatever nobody thought to redact,
// and the thing nobody thought to redact is by definition the thing
// nobody was thinking about. Here you can only ever leak what somebody
// named.
type ConfigView struct {
	NodeID    string   `json:"node_id"`
	Version   string   `json:"version,omitempty"`
	Functions []string `json:"functions"`

	Gateway  ConfigGatewayView  `json:"gateway"`
	Compute  ConfigComputeView  `json:"compute"`
	Memory   ConfigMemoryView   `json:"memory"`
	Bots     ConfigBotsView     `json:"bots"`
	Channels []ConfigChannelRow `json:"channels"`
	Snapshot ConfigSnapshotView `json:"snapshot"`

	// SnapshotLive reports the parts of Snapshot that change at runtime; it is never serialised.
	SnapshotLive func() (active bool, last *ConfigSnapshotRun) `json:"-"`
}

// ConfigSnapshotView is the scheduled snapshot export; recipients are a count, never the keys.
type ConfigSnapshotView struct {
	Target     string `json:"target,omitempty"`
	Interval   string `json:"interval,omitempty"`
	KeepLast   int    `json:"keep_last"`
	KeepWithin string `json:"keep_within,omitempty"`
	Recipients int    `json:"recipients"`
	// Active is true when this node is the leader and will export.
	Active bool               `json:"active"`
	Last   *ConfigSnapshotRun `json:"last,omitempty"`
}

// ConfigSnapshotRun is the most recent export attempt on this node since it started.
type ConfigSnapshotRun struct {
	At              time.Time `json:"at"`
	OK              bool      `json:"ok"`
	Error           string    `json:"error,omitempty"`
	GenerationID    string    `json:"generation_id,omitempty"`
	GenerationsKept int       `json:"generations_kept,omitempty"`
}

type ConfigGatewayView struct {
	Enabled     bool   `json:"enabled"`
	BindAddress string `json:"bind_address"`
	HTTPPort    int    `json:"http_port"`
	RequireAuth bool   `json:"require_auth"`
	UIEnabled   bool   `json:"ui_enabled"`
	// LoginConfigured says whether a console sign-in is possible at
	// all, NOT what the credential is. An operator locked out needs to
	// know which of the two problems they have.
	LoginConfigured bool   `json:"login_configured"`
	DefaultTimezone string `json:"default_timezone,omitempty"`
	QueueMode       string `json:"queue_mode,omitempty"`
}

type ConfigComputeView struct {
	// Providers are LABELS and roles, never endpoints or credentials.
	// A console that showed endpoints would be a console that showed
	// which host holds the API key.
	Providers        []ConfigProviderRow `json:"providers"`
	Chains           []string            `json:"chains"`
	MaxToolCalls     int                 `json:"max_tool_calls_per_turn"`
	SelfLearningMode string              `json:"self_learning_mode,omitempty"`
}

type ConfigProviderRow struct {
	Label     string   `json:"label"`
	TrustTier string   `json:"trust_tier,omitempty"`
	Roles     []string `json:"roles,omitempty"`
}

type ConfigMemoryView struct {
	Enabled       bool   `json:"enabled"`
	DreamSchedule string `json:"dream_schedule,omitempty"`
	// EmbeddingModel identifies the vector space the corpus is in,
	// which is the one thing an operator debugging bad recall needs.
	EmbeddingModel string `json:"embedding_model,omitempty"`
}

type ConfigBotsView struct {
	MaxPending   int  `json:"max_pending"`
	DrainEnabled bool `json:"drain_enabled"`
}

type ConfigChannelRow struct {
	Type    string `json:"type"`
	Enabled bool   `json:"enabled"`
}

// handleConfig serves GET /v1/config.
//
// Read-only. Editing configuration from a browser would mean a running
// node writing its own config.toml, and every reload caveat that
// section of ARCHITECTURE.md documents becomes a race somebody
// triggers by clicking Save.
func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	if _, err := s.authenticateRequest(r); err != nil {
		s.jsonErr(w, http.StatusUnauthorized, err.Error())
		return
	}
	if s.cfg.Config == nil {
		s.jsonErr(w, http.StatusServiceUnavailable, "this node does not publish its configuration")
		return
	}
	if r.Method != http.MethodGet {
		s.jsonErr(w, http.StatusMethodNotAllowed, "GET")
		return
	}
	view := *s.cfg.Config
	// A node with an enrolled user or a configured validator can log
	// somebody in; a node with neither has no console credential at all.
	if view.SnapshotLive != nil {
		view.Snapshot.Active, view.Snapshot.Last = view.SnapshotLive()
	}
	view.Gateway.LoginConfigured = len(s.cfg.Users) > 0 || s.cfg.JWTValidator != nil
	respondJSON(w, http.StatusOK, view)
}
