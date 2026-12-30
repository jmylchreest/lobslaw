package memory

import (
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// prepareWorkAudience omits unsupported work metadata so writes survive binary rollout.
func (s *Store) prepareWorkAudience(raw []byte) ([]byte, error) {
	state, err := s.ContractState()
	if err != nil {
		return nil, err
	}
	// Refuse fields newer than the active contract: older members would drop them and run the work without them.
	// Refusals are definite here; ApplyOrForward makes the pre-contract case retryable for a lagging follower.
	if state.Active < contractSessionFloor {
		var entry pb.LogEntry
		if err := proto.Unmarshal(raw, &entry); err != nil {
			return nil, proposalRefusedError{err}
		}
		if err := localOnlyRefused(&entry, state.Active); err != nil {
			return nil, proposalRefusedError{err}
		}
	}
	if state.Active >= contractReviewRetirement {
		return raw, nil
	}
	var entry pb.LogEntry
	if err := proto.Unmarshal(raw, &entry); err != nil {
		return nil, err
	}
	if !clearWorkFields(entry.ProtoReflect(), state.Active) {
		return raw, nil
	}
	return proto.Marshal(&entry)
}

// Missing audiences restore as shared unless trusted private-origin metadata narrows them.
// clearWorkFields omits new metadata before proposal while legacy readers fail closed.
func clearWorkFields(message protoreflect.Message, active uint32) bool {
	changed := false
	message.Range(func(field protoreflect.FieldDescriptor, value protoreflect.Value) bool {
		contract := fieldContract(field)
		if (contract == contractWorkAudience || contract == contractConnectorProvenance || contract == contractUntrustedExposure || contract == contractExposedActions || contract == contractWorkRestrictions) && contract > active {
			message.Clear(field)
			changed = true
			return true
		}
		switch {
		case field.IsMap():
			if field.MapValue().Kind() == protoreflect.MessageKind {
				value.Map().Range(func(_ protoreflect.MapKey, v protoreflect.Value) bool {
					changed = clearWorkFields(v.Message(), active) || changed
					return true
				})
			}
		case field.IsList():
			if field.Kind() == protoreflect.MessageKind {
				list := value.List()
				for i := 0; i < list.Len(); i++ {
					changed = clearWorkFields(list.Get(i).Message(), active) || changed
				}
			}
		case field.Kind() == protoreflect.MessageKind:
			changed = clearWorkFields(value.Message(), active) || changed
		}
		return true
	})
	return changed
}
