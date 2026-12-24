package turn

import "context"

type queueNoticeKey struct{}

// WithQueueNotice records a callback a queued provider call reports through.
// ahead counts the requests in front of this one on this node for this
// provider only; other nodes and other clients of the same model server are
// not counted. A negative ahead means the call got its slot and is starting.
func WithQueueNotice(ctx context.Context, notice func(ahead int)) context.Context {
	return context.WithValue(ctx, queueNoticeKey{}, notice)
}

// QueueNoticeFrom returns the notice recorded by WithQueueNotice, or nil.
func QueueNoticeFrom(ctx context.Context) func(ahead int) {
	notice, _ := ctx.Value(queueNoticeKey{}).(func(int))
	return notice
}
