package memory

import (
	"time"

	"github.com/jmylchreest/lobslaw/pkg/types"
)

// Package policy defaults, resource limits, and protocol bounds.
const (
	episodicFieldRetention                      = 7
	reembedNormTolerance          float64       = 1e-5
	searchCancelCheckInterval     int           = 256
	embedOutboxMaxAttempts        uint32        = 5
	embedOutboxBackoff            time.Duration = time.Hour
	embedOutboxMaxBackoff         time.Duration = 7 * 24 * time.Hour
	embedOutboxDrainLimit         int           = 100
	maxShareBatchBytes            int           = 4 << 20
	storeOpenTimeout              time.Duration = 5 * time.Second
	MaxTaskApprovalListLimit      int32         = types.MaxTaskApprovalListLimit
	DefaultTaskApprovalListLimit  int32         = 50
	maxTaskIdentityBytes          int           = 256
	maxTaskResultBytes            int           = 64 << 10
	DefaultImportance             int32         = 5
	MinImportance                 int32         = 1
	MaxImportance                 int32         = 10
	retainedSnapshots             int           = 2
	DefaultRaftHeartbeatTimeout   time.Duration = time.Second
	DefaultRaftElectionTimeout    time.Duration = 2 * time.Second
	DefaultRaftLeaderLeaseTimeout time.Duration = time.Second // Outlast short host stalls that delay quorum contact.
	DefaultRaftCommitTimeout      time.Duration = 50 * time.Millisecond
	memberReadyTTL                time.Duration = time.Second
	memberReadyProbeTimeout       time.Duration = time.Second
	leaderPollInterval            time.Duration = 200 * time.Millisecond
	stateLogInterval              time.Duration = 30 * time.Second
	stateReconcileInterval        time.Duration = 1 * time.Second
	addVoterTimeout               time.Duration = 10 * time.Second
	raftObservationBuffer         int           = 16
	DefaultDreamMaxCandidates     int           = 10
	DefaultDreamMaxMergeClusters  int           = 10
	DefaultDreamPruneThreshold    float32       = 0.1
	DefaultDreamHalfLife          time.Duration = 14 * 24 * time.Hour
	DefaultDreamCommitmentGrace   time.Duration = 24 * time.Hour
	dreamSessionImportance        int32         = 3
	reminderImportance            int32         = 4
	maxReminderLabelRunes         int           = 80
	DefaultSearchLimit            int           = 10
	minLexicalWordBytes           int           = 3
	lexicalBigramRunes            int           = 2
	DefaultSessionMaxAge          time.Duration = 24 * time.Hour
	DefaultPromptPollInterval     time.Duration = 250 * time.Millisecond
	credentialRefreshPollInterval time.Duration = 20 * time.Millisecond
	similarityNameWeight          float64       = 0.7
	similarityDescriptionWeight   float64       = 0.3
	maxDisplayedSimilarArtefacts  int           = 3
	duplicateCandidateLimit       int           = 5
	taskApprovalApplyTimeout      time.Duration = 5 * time.Second
	skillApplyTimeout             time.Duration = 5 * time.Second
	shareApplyTimeout             time.Duration = 5 * time.Second
	sessionGrantApplyTimeout      time.Duration = 5 * time.Second
	selfTaughtApplyTimeout        time.Duration = 5 * time.Second
	reembedApplyTimeout           time.Duration = 5 * time.Second
	rebindApplyTimeout            time.Duration = 5 * time.Second
	promptApplyTimeout            time.Duration = 5 * time.Second
	// keepWaitingBackstop matches the gateway's: a lost turn's approval still expires.
	keepWaitingBackstop         time.Duration = 24 * time.Hour
	pinnedApplyTimeout          time.Duration = 5 * time.Second
	enrolmentApplyTimeout       time.Duration = 5 * time.Second
	DefaultEpisodicApplyTimeout time.Duration = 5 * time.Second
	archiveApplyTimeout         time.Duration = 30 * time.Second
)

// Packed protobuf float values occupy four bytes on the wire.
const protobufFloat32Bytes int = 4

const contractWorkAudience uint32 = 6
const contractConnectorProvenance uint32 = 7

const contractUntrustedExposure uint32 = 8
const contractExposedActions uint32 = 9

const contractWorkRestrictions uint32 = 10

const contractReviewState uint32 = 11

const contractReviewRetirement uint32 = 12

const contractReviewAdmissions uint32 = 13

const contractReviewHistory uint32 = 14
const contractTaskRestart uint32 = 15
const contractSessionCAS uint32 = 16

// contractLocalOnly gates WorkRestrictions.local_only so an old binary cannot silently drop it.
const contractLocalOnly uint32 = 17

// ContractLocalOnly is the data contract that admits local-only work, for producers outside memory.
const ContractLocalOnly = contractLocalOnly

// contractHearthLocalOnly gates local-only hearth report versions so an old binary
// cannot silently drop the flag while replicating hearth artifacts.
const contractHearthLocalOnly uint32 = 18

// ContractHearthLocalOnly is the data contract that admits local-only hearth
// deliveries and jobs.
const ContractHearthLocalOnly = contractHearthLocalOnly

// contractSessionFloor gates persisted session and continuation execution floors.
const contractSessionFloor uint32 = 19

// ContractSessionFloor admits session execution floors for producers outside memory.
const ContractSessionFloor = contractSessionFloor

// promptResolveAttempts bounds retries when only the delivery status changed underneath an answer.
const promptResolveAttempts = 3

// devRetiredWaitingBucket is a dev-only index from before the approvals review; never on main.
const devRetiredWaitingBucket = "task_waiting_v1"
