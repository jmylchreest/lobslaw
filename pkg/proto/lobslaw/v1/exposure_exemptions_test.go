package lobslawv1

import (
	"testing"

	"google.golang.org/protobuf/proto"
)

func TestBotExposureExemptionsWireCompatibility(t *testing.T) {
	t.Parallel()
	for _, enabled := range []bool{false, true} {
		original := &BotRecord{
			Id: "source", Owner: "user:alice", NotifyOwnerWhenExposed: enabled,
			MessageCeilings: map[string]*ToolCeiling{"worker": {Allow: []string{"read_file"}, TrustedHandoff: enabled}},
		}
		wire, err := proto.Marshal(original)
		if err != nil {
			t.Fatal(err)
		}
		var decoded BotRecord
		if err := proto.Unmarshal(wire, &decoded); err != nil {
			t.Fatal(err)
		}
		if !proto.Equal(original, &decoded) || decoded.GetNotifyOwnerWhenExposed() != enabled ||
			decoded.GetMessageCeilings()["worker"].GetTrustedHandoff() != enabled {
			t.Fatalf("opt-in %t failed round trip: %v", enabled, &decoded)
		}
	}
}
