package console

import (
	"fmt"
	"slices"
	"testing"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestActivityCollectionBoundsAcrossQueues(t *testing.T) {
	t.Parallel()
	const limit = 3
	out := make([]InboxItemView, 0, 2*limit)
	var all []string
	for queue := range 40 {
		var items []*pb.ConsoleInboxItem
		for i := range 17 {
			id := fmt.Sprintf("%04d", i*40+queue)
			items = append(items, &pb.ConsoleInboxItem{Id: id})
			all = append(all, id)
		}
		out = collectActivity(out, items, limit)
		if len(out) > limit || cap(out) > 2*limit {
			t.Fatalf("unbounded collection: len=%d cap=%d", len(out), cap(out))
		}
	}
	slices.Sort(all)
	slices.Reverse(all)
	for i, item := range out {
		if item.ID != all[i] {
			t.Fatalf("item %d = %s, want %s", i, item.ID, all[i])
		}
	}
}
