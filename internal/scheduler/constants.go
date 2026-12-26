package scheduler

import "time"

// Package policy defaults, resource limits, and protocol bounds.
const (
	// taskHistoryLimit bounds server-written bot routine occurrence evidence.
	taskHistoryLimit                      = 20
	DefaultClaimTTL         time.Duration = 5 * time.Minute
	DefaultMaxSleep         time.Duration = 60 * time.Second
	DefaultWakeDebounce     time.Duration = 50 * time.Millisecond
	DefaultMinFireInterval  time.Duration = 250 * time.Millisecond
	DefaultRaftApplyTimeout time.Duration = 5 * time.Second
	stallSleepMultiplier    int           = 3
	barrierTimeout          time.Duration = 5 * time.Second
	// maxRunningHandlers caps running handlers; a record past it stays unclaimed for the next pass.
	maxRunningHandlers = 8
	// unservedLogInterval spaces the log line for a handler ref this node does not register.
	unservedLogInterval = 10 * time.Minute
	// maxUnservedRefs bounds the refs remembered for that rate limit.
	maxUnservedRefs = 256
)
