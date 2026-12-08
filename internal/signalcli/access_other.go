//go:build !unix

package signalcli

// searchable cannot be told without unix permissions, so a directory is
// taken as reachable, and one that cannot be listed is refused.
func searchable(string) bool { return true }
