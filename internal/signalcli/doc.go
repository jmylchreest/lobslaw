// Package signalcli runs signal-cli as a child of the node and talks to
// it over the child's stdin and stdout.
//
// signal-cli's control transports (a Unix socket, TCP, HTTP) have no
// authentication: whatever can connect can read the account's messages
// and send as it. Sandboxed tools run as the node's uid, so a socket
// would be reachable from a shell_command call. Pipes reach only the
// parent, which is why this package starts `signal-cli jsonRpc` and
// never `daemon`.
//
// Everything signal-cli writes is treated as untrusted input: each line
// is size-capped and strictly decoded, and the client sends only the
// methods its constructor allows. The data directory holds the linked
// device's identity keys in plaintext, so it is created 0700, refused
// when wider, and must sit outside every path a tool is granted.
package signalcli
