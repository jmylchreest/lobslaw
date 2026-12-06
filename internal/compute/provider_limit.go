package compute

import (
	"context"
	"errors"
	"fmt"

	"golang.org/x/sync/semaphore"
)

var errProviderBusy = errors.New("provider: concurrency slot unavailable")

type limitedChatDriver struct {
	ChatDriver
	slots *semaphore.Weighted
}

func (d *limitedChatDriver) Chat(ctx context.Context, req ChatRequest) (*ChatResponse, error) {
	// Queue for as long as the call may run: a lone provider must not fail a turn for being busy.
	if err := d.slots.Acquire(ctx, 1); err != nil {
		return nil, Permanent(fmt.Errorf("%w: %w", errProviderBusy, err))
	}
	// Chat consumes the response body before returning, including streamed HTTP bodies.
	defer d.slots.Release(1)
	if err := ctx.Err(); err != nil {
		return nil, Permanent(fmt.Errorf("%w: %w", errProviderBusy, err))
	}
	return d.ChatDriver.Chat(ctx, req)
}
