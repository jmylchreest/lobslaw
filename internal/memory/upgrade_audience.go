package memory

import (
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// prepareWorkAudience omits unsupported audiences so ordinary writes survive binary rollout.
func (s *Store) prepareWorkAudience(raw []byte) ([]byte, error) {
	state, err := s.ContractState()
	if err != nil {
		return nil, err
	}
	if state.Active >= contractWorkAudience {
		return raw, nil
	}
	var entry pb.LogEntry
	if err := proto.Unmarshal(raw, &entry); err != nil {
		return nil, err
	}
	if !clearWorkAudience(entry.ProtoReflect()) {
		return raw, nil
	}
	return proto.Marshal(&entry)
}

// Missing audiences restore as shared unless trusted private-origin metadata narrows them.
func clearWorkAudience(message protoreflect.Message) bool {
	changed := false
	message.Range(func(field protoreflect.FieldDescriptor, value protoreflect.Value) bool {
		if fieldContract(field) == contractWorkAudience {
			message.Clear(field)
			changed = true
			return true
		}
		switch {
		case field.IsMap():
			if field.MapValue().Kind() == protoreflect.MessageKind {
				value.Map().Range(func(_ protoreflect.MapKey, v protoreflect.Value) bool {
					changed = clearWorkAudience(v.Message()) || changed
					return true
				})
			}
		case field.IsList():
			if field.Kind() == protoreflect.MessageKind {
				list := value.List()
				for i := 0; i < list.Len(); i++ {
					changed = clearWorkAudience(list.Get(i).Message()) || changed
				}
			}
		case field.Kind() == protoreflect.MessageKind:
			changed = clearWorkAudience(value.Message()) || changed
		}
		return true
	})
	return changed
}
