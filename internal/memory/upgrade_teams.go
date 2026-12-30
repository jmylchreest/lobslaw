package memory

import (
	"slices"

	"google.golang.org/protobuf/reflect/protoreflect"
)

var teamBuckets = []string{BucketBots, BucketGroups, BucketBotInbox, bucketTaskHistory, bucketInboxActivity, bucketInboxNotifications, bucketInboxNotificationKeys}

func isTeamBucket(name string) bool { return slices.Contains(teamBuckets, name) }

func isReviewBucket(name string) bool {
	return slices.Contains(reviewBuckets, name)
}

func isReviewHistoryBucket(name string) bool { return slices.Contains(reviewHistoryBuckets, name) }

func isReviewRetirementBucket(name string) bool {
	return slices.Contains(reviewRetirementBuckets, name)
}

// bucketAbsent reports whether opening or restoring a store should skip creating a bucket.
func bucketAbsent(name string, active uint32) bool {
	return (active < contractReviewHistory && isReviewHistoryBucket(name)) ||
		(active < contractReviewAdmissions && name == bucketReviewInboxAdmissions) ||
		(active < contractTeams && isTeamBucket(name)) ||
		(active < contractEmbedOutbox && name == BucketEmbedOutbox) ||
		(active < contractReviewState && isReviewBucket(name)) ||
		(active < contractReviewRetirement && isReviewRetirementBucket(name))
}

// Data contracts that introduced persisted features.
const (
	contractTeams       uint32 = 2
	contractEmbedOutbox uint32 = 3
	contractWatchState  uint32 = 4
	contractBotCapacity uint32 = 5
)

// contractFeatures names what each contract admits, for refusals.
var contractFeatures = map[uint32]string{
	contractTeams:               "task/bot execution metadata",
	contractWatchState:          "watch state",
	contractBotCapacity:         "bot group capacity",
	contractWorkAudience:        "work audience",
	contractConnectorProvenance: "connector provenance",
	contractUntrustedExposure:   "untrusted exposure",
	contractExposedActions:      "exposed actions",
	contractWorkRestrictions:    "delegated work restrictions",
	contractReviewState:         "review state",
	contractReviewRetirement:    "review retirement bound",
	contractLocalOnly:           "local-only work",
	contractHearthLocalOnly:     "hearth local-only",
	contractSessionFloor:        "session execution floor",
}

// LogEntry payload field numbers of the review records.
const (
	reviewPayloadFirst protoreflect.FieldNumber = 103
	reviewPayloadLast  protoreflect.FieldNumber = 106
)

// namedFieldContracts pins the contract of fields identified by message and
// name rather than by field number. Hoisted out of fieldContract to keep its
// cyclomatic complexity under the linter ceiling; the lookup runs ahead of
// the number ranges below, so precedence is unchanged.
var namedFieldContracts = map[[2]string]uint32{
	{"WorkRestrictions", "local_only"}:            contractLocalOnly,
	{"SessionRecord", "routing_floor"}:            contractSessionFloor,
	{"SessionRecord", "local_only"}:               contractSessionFloor,
	{"Continuation", "routing_min_trust_tier"}:    contractSessionFloor,
	{"RunTurnRequest", "routing_min_trust_tier"}:  contractSessionFloor,
	{"RunTurnResponse", "routing_min_trust_tier"}: contractSessionFloor,
}

// fieldContract is the contract that introduced a field. These change
// behaviour, not presentation: an older runner would silently ignore them.
func fieldContract(field protoreflect.FieldDescriptor) uint32 {
	if c, ok := namedFieldContracts[[2]string{string(field.ContainingMessage().Name()), string(field.Name())}]; ok {
		return c
	}
	if field.Name() == "work_restrictions" || field.Name() == "message_ceilings" {
		return contractWorkRestrictions
	}
	if field.Name() == "untrusted_exposure" {
		return contractUntrustedExposure
	}
	if field.Name() == "connector_provenance" {
		return contractConnectorProvenance
	}
	number := field.Number()
	switch field.ContainingMessage().Name() {
	case "BotRecord":
		if field.Name() == "exposed_actions" {
			return contractExposedActions
		}
	case "LogEntry":
		if field.Name() == "bot_group_limit" {
			return contractBotCapacity
		}
		if number >= reviewPayloadFirst && number <= reviewPayloadLast {
			return contractReviewState
		}
	case "ScheduledTaskRecord":
		if number == 15 {
			return contractWorkAudience
		}
	case "BotInboxItem":
		if number == 27 {
			return contractWorkAudience
		}
	case "Continuation":
		if number == 18 {
			return contractWorkAudience
		}
		if number >= 14 && number <= 17 {
			return contractTeams
		}
	case "SessionMessage":
		if number == 10 {
			return contractTeams
		}
	case "TaskApprovalRecord":
		if number >= 101 && number <= 106 {
			return contractTeams
		}
	case "AgentCommitment":
		if number == 14 {
			return contractWatchState
		}
	}
	return 1
}

// fieldAbove returns the contract of a set field, at any depth, newer than active; 0 when there is none.
func fieldAbove(message protoreflect.Message, active uint32) uint32 {
	var found uint32
	message.Range(func(field protoreflect.FieldDescriptor, value protoreflect.Value) bool {
		if c := fieldContract(field); c > active {
			found = c
			return false
		}
		switch {
		case field.IsMap():
			if field.MapValue().Kind() == protoreflect.MessageKind {
				value.Map().Range(func(_ protoreflect.MapKey, v protoreflect.Value) bool {
					found = fieldAbove(v.Message(), active)
					return found == 0
				})
			}
		case field.IsList():
			if field.Kind() == protoreflect.MessageKind {
				list := value.List()
				for i := 0; i < list.Len() && found == 0; i++ {
					found = fieldAbove(list.Get(i).Message(), active)
				}
			}
		case field.Kind() == protoreflect.MessageKind:
			found = fieldAbove(value.Message(), active)
		}
		return found == 0
	})
	return found
}
