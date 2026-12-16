# mTLS

All inter-node and gateway traffic is mutual-TLS, signed by a per-cluster CA.

> [!NOTE]
> This page covers the **cluster** CA, which signs nodes. There is a second CA that
> signs **people** — see [Operator credentials and the two
> CAs](operator-credentials.md). The separation is deliberate and the reasoning
> there is worth reading before touching either.

## What's protected

| Surface | Protocol | Auth |
|---|---|---|
| Raft consensus | TCP, length-prefixed framing | mTLS via cluster CA |
| Inter-node gRPC (memory writes, audit replay) | gRPC over HTTP/2 | mTLS via cluster CA |
| Gateway → user | TLS to client (or reverse proxy) | mTLS optional, JWT/OAuth or channel-specific |
| Gateway → cluster | gRPC | mTLS via cluster CA |
| Operator CLI → cluster | gRPC | mTLS via **operator** CA |
| Enrolment (`enrol request` / `status`) | gRPC, separate listener | **Server-auth TLS only** — the caller has no certificate yet |

Every node has:

- The cluster CA cert (`certs/ca.pem`) — public, distributed.
- Its own keypair signed by the CA (`certs/node.pem` + `certs/node-key.pem`).
- The CA private key (`certs/ca-key.pem`) belongs **only on the bootstrap host**. `lobslaw init` does not keep it there: it writes `ca-key.pem` into the node's own `certs/` directory, beside `node-key.pem`. On a node set up that way, the key stays on that node until you move it, so a compromise of the node lets an attacker mint node certificates that peers accept.

For a single-node deployment, mTLS is still wired — it covers the gateway listen socket and is the foundation for adding peers later without changing trust roots. You're paying minimal cost for considerable future flexibility.

## Cert rotation

Certs are reloaded by `SIGHUP` without process restart. The mechanism:

```go
type NodeCreds struct {
    cert atomic.Pointer[tls.Certificate]
    paths NodeCredsPaths
}

func (c *NodeCreds) Reload() error {
    new, err := tls.LoadX509KeyPair(c.paths.Cert, c.paths.Key)
    if err != nil { return err }
    c.cert.Store(&new)
    return nil
}
```

`tls.Config.GetCertificate` reads via `c.cert.Load()`. Atomic swap — in-flight handshakes finish with their original cert; the next handshake picks up the new one. No connection interruption.

The `cmd/lobslaw/main.go` SIGHUP handler calls `NodeCreds.Reload` on every signal:

```bash
# After replacing certs/node.pem + certs/node-key.pem:
kill -HUP $(pidof lobslaw)
```

You should see in logs:

```
INFO  mtls: certs reloaded subject=CN=node-XXX serial=...
```

## Bootstrap

```bash
# 1. CA — once per cluster
lobslaw cluster ca-init \
  --ca-cert certs/ca.pem \
  --ca-key  certs/ca-key.pem

# 2. Node cert — once per node
lobslaw cluster sign-node \
  --ca-cert  certs/ca.pem \
  --ca-key   certs/ca-key.pem \
  --node-cert certs/node.pem \
  --node-key  certs/node-key.pem \
  --node-id  $(lobslaw nodeid)
```

`lobslaw nodeid` deterministically derives an ID from the host's `/etc/machine-id` (with operator override via `--node-id-override`). Two nodes can't share an ID; the cert's CN is the ID, so collisions are caught at signing time.

For multi-node:

1. Run `ca-init` on the bootstrap host.
2. Copy `ca.pem` (only — **not** `ca-key.pem`) to peers.
3. On each peer, run `sign-node` against a copy of the CA key kept on the bootstrap host (over a side channel: SSH, password-protected file transfer, etc.).
4. Discard the CA private key when no further joins are anticipated, or keep it offline.

A node started with `lobslaw init` already has `certs/ca-key.pem`. Once its peers are signed, move that file to the same offline storage as the bootstrap copy. To sign a later node, copy the key back to the signing node for that one call, and pass it explicitly:

```bash
lobslaw cluster sign-node \
  --ca-cert   certs/ca.pem \
  --ca-key    /secure/offline/ca-key.pem \
  --node-cert certs/node-2.pem \
  --node-key  certs/node-2-key.pem \
  --node-id   node-2
```

`--config` only finds the key when it sits beside `ca.pem`, so pass `--ca-key` explicitly. Delete the copy on the node when signing is done.

## Trust model

A **peer** is trusted iff its cert is signed by the cluster CA — and that is the
only thing the cluster CA signs.

An **operator** is trusted iff their cert is signed by the operator CA. Such a
certificate is `ClientAuth`-only, carries `OU=operator`, and is refused on the
raft transport, so holding one lets you administer the cluster and never join it.
The two roots and why they are separate are covered in [Operator credentials and
the two CAs](operator-credentials.md).

Concretely, a node's `ClientCAs` pool holds both roots while its `RootCAs` pool
holds only the cluster CA — so an operator credential can never be presented *by*
something this node dials.

There is no per-cert revocation list today (a deferred feature; the current
alternative is rotating a CA and re-issuing). Rotating the operator CA is cheap —
every operator re-enrols — which is part of why it is a separate key.

The cluster MemoryKey (separate from mTLS) seeds AEAD on the credentials bucket; rotation is the operator's responsibility post-incident.

## Common pitfalls

- **CN must equal node ID.** `cluster sign-node` enforces this; manual signing won't.
- **CA private key on every host.** Don't. It only needs to be where you sign certs, and ideally only when signing. The *operator* CA key is the exception — it is online by design, which is exactly why it is not the cluster CA.
- **Sending an operator private key over a chat channel.** It lands in a message store, a phone backup, and this cluster's own transcripts. Use `lobslaw enrol`, where the key is generated on the laptop and never moves.
- **Cert with no SAN.** The signing helper sets a SAN of `<node-id>` and `<node-id>.cluster.local`. Manual workflows that omit SANs cause Go's TLS verifier to reject the handshake.
- **System time skew.** mTLS cert validity is ±5 min by default — large clock drift between peers breaks consensus joins. Run NTP.

## Reference

- `pkg/mtls/mtls.go` — `NodeCreds` + atomic.Pointer reload
- `pkg/mtls/sign.go` — CA + node-cert signing helpers
- `pkg/mtls/operator_ca.go` — the operator root and CSR signing
- `cmd/lobslaw/cluster.go` — `cluster ca-init` + `cluster sign-node` + `cluster export-operator`
- `cmd/lobslaw/main.go` — SIGHUP handler wiring
