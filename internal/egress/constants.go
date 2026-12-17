package egress

import (
	"time"
)

const (
	proxyReadHeaderTimeout time.Duration = 10 * time.Second
	proxyMaxIdleConns      int           = 100
	proxyIdleConnTimeout   time.Duration = 90 * time.Second
)

// proxyMaxIdleConnsPerHost keeps a council fan-out (4) and its turn warm; net/http keeps 2.
const proxyMaxIdleConnsPerHost int = 8

// proxyTLSHandshakeTimeout matches http.DefaultTransport; a handshake past it is a dead peer.
const proxyTLSHandshakeTimeout time.Duration = 10 * time.Second

const mcpRolePrefix = "mcp/"

// RemoteRolePrefix names the egress role of one declared [[remote]].
const RemoteRolePrefix = "remote/"

// GitHubArchiveHost serves signed repository archive downloads.
const GitHubArchiveHost = "codeload.github.com"
