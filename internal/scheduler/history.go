package scheduler

import (
	"slices"

	"google.golang.org/protobuf/proto"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// Occurrence time is the retry key, so a replay cannot consume another history slot.
func mergeTaskHistory(current, additions []*pb.ScheduledTaskRun) []*pb.ScheduledTaskRun {
	out := slices.Clone(current)
	for _, run := range additions {
		if run == nil || run.At == nil {
			continue
		}
		i := slices.IndexFunc(out, func(old *pb.ScheduledTaskRun) bool { return proto.Equal(old.GetAt(), run.At) })
		copy := proto.Clone(run).(*pb.ScheduledTaskRun)
		if i >= 0 {
			out[i] = copy
		} else {
			out = append(out, copy)
		}
	}
	slices.SortStableFunc(out, func(a, b *pb.ScheduledTaskRun) int { return b.GetAt().AsTime().Compare(a.GetAt().AsTime()) })
	if len(out) > taskHistoryLimit {
		out = out[:taskHistoryLimit]
	}
	return out
}
