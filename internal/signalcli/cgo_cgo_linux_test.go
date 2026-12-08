//go:build linux && cgo

package signalcli

// cgoBuild: the proxy relay refuses to run from a cgo binary.
const cgoBuild = true
