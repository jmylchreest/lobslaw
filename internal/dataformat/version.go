// Package dataformat defines persisted compatibility independently of transports,
// storage engines and application features. Adapters own locking and publication.
package dataformat

import (
	"context"
	"fmt"
)

const (
	StateVersion    = 19
	LogVersion      = 1
	PhysicalVersion = 1
	// ClusterProtocol changes when committed data cannot be read by all peers.
	// This initial release deliberately requires a coordinated cluster upgrade.
	ClusterProtocol                  = SessionFloorProtocol
	SessionFloorProtocol             = "lobslaw-data-v19-session-floor"
	HearthLocalOnlyProtocol          = "lobslaw-data-v18-hearth-local-only"
	LocalOnlyProtocol                = "lobslaw-data-v17-local-only"
	SessionCASProtocol               = "lobslaw-data-v16-session-cas"
	TaskRestartProtocol              = "lobslaw-data-v15-task-restart"
	ReviewHistoryProtocol            = "lobslaw-data-v14-review-history"
	ReviewAdmissionsProtocol         = "lobslaw-data-v13-review-admissions"
	ReviewRetirementProtocol         = "lobslaw-data-v12-review-retirement"
	ReviewStateProtocol              = "lobslaw-data-v11-review-state"
	WorkRestrictionsStateProtocol    = "lobslaw-data-v10-work-restrictions"
	ExposedActionsStateProtocol      = "lobslaw-data-v9-exposed-actions"
	UntrustedExposureStateProtocol   = "lobslaw-data-v8-untrusted-exposure"
	ConnectorProvenanceStateProtocol = "lobslaw-data-v7-connector-provenance"
	WorkAudienceStateProtocol        = "lobslaw-data-v6-work-audience"
	BotCapacityStateProtocol         = "lobslaw-data-v5-bot-capacity"
	WatchStateProtocol               = "lobslaw-data-v4-watch"
	EmbedOutboxStateProtocol         = "lobslaw-data-v3-embed-outbox"
	TeamsStateProtocol               = "lobslaw-data-v2-teams"
	PreviousStateProtocol            = "lobslaw-data-v1-main"
	LegacyMain                       = "main-v0"
	LegacyTeams                      = "pr348-v0"
	LegacyTeamsEarly                 = "pr348-early-v0"
)

// StateProtocol is the protocol a state at version records; "" for a version this binary cannot read.
func StateProtocol(version int) string {
	switch version {
	case 1:
		return PreviousStateProtocol
	case 2:
		return TeamsStateProtocol
	case 3:
		return EmbedOutboxStateProtocol
	case 4:
		return WatchStateProtocol
	case 5:
		return BotCapacityStateProtocol
	case 6:
		return WorkAudienceStateProtocol
	case 7:
		return ConnectorProvenanceStateProtocol
	case 8:
		return UntrustedExposureStateProtocol
	case 9:
		return ExposedActionsStateProtocol
	case 10:
		return WorkRestrictionsStateProtocol
	case 11:
		return ReviewStateProtocol
	case 12:
		return ReviewRetirementProtocol
	case 13:
		return ReviewAdmissionsProtocol
	case 14:
		return ReviewHistoryProtocol
	case 15:
		return TaskRestartProtocol
	case 16:
		return SessionCASProtocol
	case 17:
		return LocalOnlyProtocol
	case 18:
		return HearthLocalOnlyProtocol
	case StateVersion:
		return ClusterProtocol
	}
	return ""
}

// CompatibleState reports whether a recorded version and protocol are a pair this binary reads.
func CompatibleState(version int, protocol string) bool {
	return protocol != "" && StateProtocol(version) == protocol
}

type Step[T any] struct {
	From  int
	To    int
	Name  string
	Apply func(context.Context, T) (T, error)
}

// Upgrade accepts only a complete, strictly increasing path. The caller supplies
// an isolated value/copy: this runner never publishes partially migrated data.
func Upgrade[T any](ctx context.Context, value T, from, current int, steps []Step[T]) (T, error) {
	if from < 0 || from > current {
		return value, fmt.Errorf("unsupported data version %d (current %d)", from, current)
	}
	for from < current {
		if err := ctx.Err(); err != nil {
			return value, err
		}
		var selected *Step[T]
		for i := range steps {
			if steps[i].From != from {
				continue
			}
			if selected != nil {
				return value, fmt.Errorf("ambiguous migration from version %d", from)
			}
			selected = &steps[i]
		}
		if selected == nil || selected.To <= from || selected.To > current || selected.Apply == nil {
			return value, fmt.Errorf("no migration path from version %d to %d", from, current)
		}
		var err error
		value, err = selected.Apply(ctx, value)
		if err != nil {
			return value, fmt.Errorf("migration %s: %w", selected.Name, err)
		}
		from = selected.To
	}
	return value, ctx.Err()
}
