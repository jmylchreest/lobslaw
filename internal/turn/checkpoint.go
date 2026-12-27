package turn

import (
	"context"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// CheckpointSink retains private execution state; nil marks possible subsequent tool effects.
type CheckpointSink func(*pb.Continuation) error

type checkpointSinkKey struct{}

// WithCheckpointSink attaches a server-owned sink without adding it to transport requests.
func WithCheckpointSink(ctx context.Context, sink CheckpointSink) context.Context {
	return context.WithValue(ctx, checkpointSinkKey{}, sink)
}

// TakeCheckpointSink prevents delegated turns from overwriting their caller's checkpoint.
func TakeCheckpointSink(ctx context.Context) (context.Context, CheckpointSink) {
	sink, _ := ctx.Value(checkpointSinkKey{}).(CheckpointSink)
	return WithCheckpointSink(ctx, nil), sink
}
