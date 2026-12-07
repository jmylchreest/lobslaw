//go:build linux && cgo

package mcp

// cgoBuild: the proxy relay refuses to run from a cgo binary.
const cgoBuild = true
