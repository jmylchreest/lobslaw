package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/jmylchreest/lobslaw/internal/memory"
)

// Writing to a stopped node's state.db is not the same as writing
// through the node.
//
// The write reaches this node's state.db only, and whether it survives
// the next start turns on the raft snapshot. With a snapshot on disk the
// node restores that snapshot over the whole database at boot, and the
// direct write is gone, after the tool reported success. Without one the
// FSM skips the log entries it has already applied, so the write stays.
//
// This has been learned twice at the cost of a wrong conclusion each
// time (see the lobslaw-durable-writes-go-through-raft decision), and
// both times the tool reported success. Every offline form that mutates
// now says so before it does — and where a snapshot is already on disk
// it refuses the write outright, because there the undoing is certain.

// errOfflineSnapshot marks a write refused because a raft snapshot would
// replace state.db at the next start and undo it. The refusal carries no
// advice of its own: each command is pointed at a recovery that exists,
// via offlineRecovery.
var errOfflineSnapshot = errors.New("refused: this node has a raft snapshot, " +
	"which replaces state.db on its next start, so a direct write would be " +
	"undone")

// errOfflineHardLink marks a write refused because hard links hide the owning data directory.
var errOfflineHardLink = errors.New("refused: state.db has multiple hard links")

// refuseOfflineWriteWithSnapshot refuses an offline write when the node's
// data directory holds a completed raft snapshot. The next start restores
// that snapshot over the whole of state.db, so the write would be undone
// silently; refusing is kinder than a write that unwinds itself. The check
// is read-only and fails closed: if the snapshot directory cannot be read,
// the write is refused too rather than guessed at. The refusal closes with
// a recovery pointing at something that actually exists for the command.
// Multiple hard links also cause refusal: the path cannot establish the owning data directory.
// File metadata errors also fail closed because the link count cannot then be checked.
func refuseOfflineWriteWithSnapshot(statePath, subcommand string) error {
	suppliedDir := filepath.Dir(statePath)
	resolvedPath := statePath
	present, err := memory.RaftSnapshotPresent(suppliedDir)
	if err != nil {
		return fmt.Errorf("%s: cannot check for a raft snapshot: %w", subcommand, err)
	}
	if !present {
		// --state-db may be a symlink: bbolt writes the real file, so check its directory too.
		var resolveErr error
		resolvedPath, resolveErr = filepath.EvalSymlinks(statePath)
		switch {
		case errors.Is(resolveErr, fs.ErrNotExist):
			// Nothing to resolve; the supplied directory above is the whole check.
			resolvedPath = statePath
		case resolveErr != nil:
			return fmt.Errorf("%s: cannot check for a raft snapshot: %w", subcommand, resolveErr)
		case filepath.Dir(resolvedPath) != suppliedDir:
			present, err = memory.RaftSnapshotPresent(filepath.Dir(resolvedPath))
			if err != nil {
				return fmt.Errorf("%s: cannot check for a raft snapshot: %w", subcommand, err)
			}
		}
	}
	if present {
		return fmt.Errorf("%s: %w; %s", subcommand, errOfflineSnapshot, offlineRecovery(subcommand))
	}
	info, err := os.Stat(resolvedPath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("%s: cannot check for a raft snapshot: %w", subcommand, err)
	}
	linked, ok := offlineHardLinked(info)
	if !ok {
		return fmt.Errorf("%s: cannot check for a raft snapshot: cannot read the link count of %s", subcommand, resolvedPath)
	}
	if linked {
		return fmt.Errorf("%s: %w, so the node's data directory and its raft snapshots cannot be found; remove the extra links, or %s", subcommand, errOfflineHardLink, offlineRecovery(subcommand))
	}
	return nil
}

// offlineRecovery is the next move a refused command should be told about.
// Most offline writers have a live counterpart, so "run it against the
// running node" is the answer; learned discard is the exception — it has
// no live form, so sending the operator to one sends them round the loop.
// Its archive counterpart does have a live form, so that is named instead.
func offlineRecovery(subcommand string) string {
	if subcommand == "learned discard" {
		return "discard has no live form — archive each artefact on a running " +
			"node instead: lobslaw learned archive <id> <reason>"
	}
	return "run the command against the running node instead"
}

// warnOfflineWrite prints the durability caveat for a direct write.
//
// Printed before the write rather than after, so somebody reading the
// output as it scrolls sees the warning above the thing it is about.
// Not itself a refusal: a cluster that will not start is exactly when
// this is the only way in, and refusing would remove the recourse it
// exists to provide. A snapshot already on disk is the exception — there
// refuseOfflineWriteWithSnapshot stops the write before it begins.
func warnOfflineWrite(w io.Writer, subcommand string) {
	_, _ = fmt.Fprintf(w, "WARNING: %s is writing directly to state.db.\n", subcommand)
	_, _ = fmt.Fprintln(w,
		"  The write reaches this node's state.db only, and survives the next start")
	_, _ = fmt.Fprintln(w,
		"  only while the node holds no raft snapshot: with a snapshot on disk the")
	_, _ = fmt.Fprintln(w,
		"  node restores it over the whole database at boot and the write is gone.")
	_, _ = fmt.Fprintln(w,
		"  Where a snapshot is already present this command refuses instead.")
	_, _ = fmt.Fprintln(w,
		"  Run the same command against a running node to write through raft.")
	_, _ = fmt.Fprintln(w)
}
