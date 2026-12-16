package node

import (
	"testing"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestReviewScheduleBindsOwnerBotAndExplicitScope(t *testing.T) {
	good := func() *pb.ScheduledTaskRecord {
		return &pb.ScheduledTaskRecord{Owner: "bot:flint", Params: map[string]string{"requested_by": "user:alice", "responsibility": "review", "repository": "acme/app", "pr": "7", "rules": "[\"docs/dev/README.md\"]"}}
	}
	if _, err := reviewScheduleInput(good()); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"requested_by", "responsibility", "repository", "pr", "rules"} {
		t.Run(key, func(t *testing.T) {
			r := good()
			delete(r.Params, key)
			if _, err := reviewScheduleInput(r); err == nil {
				t.Fatal("missing scope admitted")
			}
		})
	}
	r := good()
	r.Owner = "user:alice"
	if _, err := reviewScheduleInput(r); err == nil {
		t.Fatal("non-bot schedule admitted")
	}
	r = good()
	r.Params["rules"] = "[]"
	if _, err := reviewScheduleInput(r); err == nil {
		t.Fatal("empty rules admitted")
	}
}
func TestReviewHandlerIsDormantWithoutDependencies(t *testing.T) {
	n := &Node{}
	if err := n.runReviewTask(t.Context(), &pb.ScheduledTaskRecord{}); err == nil {
		t.Fatal("unconfigured handler ran")
	}
}
