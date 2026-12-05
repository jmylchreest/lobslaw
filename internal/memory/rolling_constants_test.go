package memory_test

import "time"

const (
	rollingReadyTimeout     = 60 * time.Second
	rollingStatusTimeout    = 2 * time.Second
	rollingHeartbeatTimeout = 2 * time.Second
	rollingElectionTimeout  = 4 * time.Second
)
