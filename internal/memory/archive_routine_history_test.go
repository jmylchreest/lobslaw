package memory

import (
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/dynamicpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// A binary from before routine history refuses to export a store that has it, rather than dropping it.
func TestArchiveRoutineHistoryNeedsTheWritingBinary(t *testing.T) {
	t.Parallel()
	rec := &lobslawv1.ScheduledTaskRecord{Id: "routine", Owner: "bot:worker", History: []*lobslawv1.ScheduledTaskRun{{At: timestamppb.New(time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)), Outcome: "queued"}}}
	raw, err := proto.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	current := &lobslawv1.ScheduledTaskRecord{}
	if err := proto.Unmarshal(raw, current); err != nil {
		t.Fatal(err)
	}
	if err := portableMessage(current.ProtoReflect()); err != nil {
		t.Fatalf("current binary refused routine history: %v", err)
	}

	file := protodesc.ToFileDescriptorProto(rec.ProtoReflect().Descriptor().ParentFile())
	for _, msg := range file.MessageType {
		if msg.GetName() != "ScheduledTaskRecord" {
			continue
		}
		kept := msg.Field[:0]
		for _, f := range msg.Field {
			if f.GetName() != "history" {
				kept = append(kept, f)
			}
		}
		msg.Field = kept
	}
	old, err := protodesc.NewFile(file, protoregistry.GlobalFiles)
	if err != nil {
		t.Fatal(err)
	}
	previous := dynamicpb.NewMessage(old.Messages().ByName("ScheduledTaskRecord"))
	if err := proto.Unmarshal(raw, previous); err != nil {
		t.Fatal(err)
	}
	if err := portableMessage(previous); err == nil {
		t.Fatal("a binary without routine history exported the record and lost its history")
	}
}
