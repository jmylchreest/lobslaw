package mcp

import (
	"time"
)

const (
	serverConnectTimeout     time.Duration = 30 * time.Second
	stdioWaitDelay           time.Duration = time.Second
	stdioShutdownTimeout     time.Duration = time.Second
	sseFrameQueueCapacity    int           = 16
	sseErrorPreviewBytes     int64         = 512
	sseInitialBufferBytes    int           = 64 * 1024
	sseMaxFrameBytes         int           = 4 * 1024 * 1024
	sseResponseDrainBytes    int64         = 1 << 20
	sseMaxRedirects          int           = 10
	remoteSchemaMaxDepth     int           = 32
	dependencyInstallTimeout time.Duration = 5 * time.Minute
)
