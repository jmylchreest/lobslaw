# Cluster Membership

Adding and removing nodes (only relevant for multi-node deployments — skip if you're running single-node).

When a node restarts after `[cluster] advertise_addr` changes, it automatically updates its recorded Raft address through the leader. Its node ID and existing data are preserved.

## Adding a node

1. **Generate a node cert** for the new host, signed by the existing CA:

   ```bash
   # On the bootstrap host
   lobslaw cluster sign-node \
     --ca-cert  certs/ca.pem \
     --ca-key   certs/ca-key.pem \
     --node-cert /tmp/node-4.pem \
     --node-key  /tmp/node-4-key.pem \
     --node-id  node-4
   ```

2. **Copy** `ca.pem`, `node-4.pem`, `node-4-key.pem` to the new host.

3. **Configure** the new host's `config.toml` with:

   ```toml
   [cluster]
   node_id = "node-4"
   peers   = ["node-1:7000", "node-2:7000", "node-3:7000"]   # existing
   ```

4. **Boot** lobslaw on the new host.

5. **Add the peer to consensus** — on any existing node:

   ```bash
   # (CLI surface here is roadmap; today this happens via the cluster admin gRPC)
   lobslaw cluster add-peer --id node-4 --address node-4:7000
   ```

The new node fetches a snapshot from the leader, replays the live raft log, joins quorum.

## Removing a member

An authenticated operator can remove a member through the leader:

```bash
lobslaw cluster upgrade remove --context prod --member node-3
```

To retire a host, transfer leadership away first if it is the leader:

```bash
lobslaw cluster upgrade transfer --context prod --member node-2
```

Then stop the retiring node (`kill -TERM`) and remove it with the command above. The removed member can already be offline and is not probed. Wipe its data directory when decommissioning the host; it contains replicated data, including encrypted credentials.

Removal is refused for the leader (transfer leadership first), an unknown ID, the last voter, or while an upgrade transition is prepared. The leader must also verify the identities of a reachable majority of the voters that would remain, including itself. The existing cluster must still have quorum to commit the removal. Unreachable members are never removed automatically.

## Replacing a failed node

A failed node looks the same as a removed-and-re-added node:

1. `lobslaw cluster upgrade remove --context prod --member <failed-id>`
2. Provision a new host (different node ID).
3. Add it via the steps above.

There's no surface for "transplant the failed node's identity" — the new host gets a new ID. Raft considers it a fresh peer.

## Quorum loss

If you lose enough nodes to break quorum (2 out of 3, 3 out of 5, etc.), writes stall. Reads continue.

To recover:

- **If the offline nodes can be brought back:** start them. Quorum reforms, writes resume.
- **If they can't be:** you're in unsafe-recovery territory. `cmd/lobslaw cluster reset` exists for this — but it discards uncommitted entries. Use only if you understand the consequences.

For a personal-assistant cluster, the safer answer is: **run an odd number, on hardware you can recover**, and accept that quorum loss = data-loss-bounded outage.

## Migration

Moving the cluster to new hardware:

1. Stand up new nodes alongside old (so quorum stays intact).
2. Add new nodes to consensus one at a time; each fetches snapshot + log.
3. Transfer leadership to a new node, then stop and remove old nodes one at a time; each step keeps quorum.
4. Decommission old hardware.

Don't try to "back up bolt files and restore on new host" — raft state needs to migrate through proper consensus channels, not file copies.

## Reference

- `internal/discovery/registry.go` — peer registry
- `internal/memory/raft.go` — membership additions via `AddVoterContext`
- `internal/memory/upgrade.go` — operator removal via `RemoveServer`
- `cmd/lobslaw/cluster_upgrade.go` — operator upgrade and membership commands
