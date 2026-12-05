package memory

import "time"

const (
	// Race instrumentation and shared runners can stall even a single-node commit.
	testRaftTimeout          = 60 * time.Second
	testRaftPollInterval     = 20 * time.Millisecond
	testRaftHeartbeatTimeout = 2 * time.Second
	testRaftElectionTimeout  = 4 * time.Second
)
