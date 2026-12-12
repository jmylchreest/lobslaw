# Hob rename checklist

Planning only. The working proposal is **Hob** for the product, `hob` for the executable and repository, and `HOB_` for new environment settings. Confirm these choices before implementation. Track an owner, PR or issue, target release and verification evidence for each group.

**Release rule.** An existing installation must open the same data, recognise the same peers and enforce the same permissions after the upgrade. A branding release should require no Raft contract change, certificate rotation or data rewrite. Keep the docs website on an independent release schedule.

## 1. Agree the scope and capture the baseline

- [ ] Choose the owner, repository, module, package, product spelling, CLI and public domain. Check for collisions with existing repositories, commands, packages and trademarks. Decide how UI copy distinguishes Hob from an individual hob, the workshop and Hearth.
- [ ] Decide how long the old CLI, configuration inputs, installation URLs and image names will work. Record a removal criterion and support contact for each. Give operators a migration guide before changing defaults.
- [ ] Freeze a last-known-good commit, release assets, image digests, model checksums and supported peer versions. Record the actual deployment settings and a tested recovery procedure without copying secrets into issues.
- [ ] List downstream consumers and coordinate outstanding branches. Recheck #534, #606 and #607 for old paths, generated bindings and setup instructions if still open. Separate mechanical import edits from behaviour changes.
- [ ] Repeat the inventory on the chosen base and classify each hit as rename, alias, retain by design or historical. Include filename-only hits, mixed case, escaped test URLs, generated files and strings assembled at runtime.

At `bc1c15bc`, 1,385 tracked files outside AIDE contained the name, including 1,115 Go files with the repository path. The 157 distinct uppercase tokens include test inputs and partial prefixes. Dynamic provider, storage and credential names need separate tests.

```sh
git ls-files | grep -i lobslaw
git grep -il lobslaw HEAD -- ':!.aide' | wc -l
git grep -il github.com/jmylchreest/lobslaw HEAD -- '*.go' | wc -l
git grep -hoE 'LOBSLAW_[A-Z_0-9]+' HEAD -- ':!.aide' | sort -u
git grep -in lobslaw HEAD -- ':!.aide' ':!*.pb.go' ':!*_pb.ts'
```

## 2. Protect compatibility before changing names

Keep these identifiers stable for the first release. Give any later change its own compatibility review, migration and rollback tests.

| Surface | What to preserve and why | Where to start |
|---|---|---|
| RPC identity | `lobslaw.v1`, `lobslaw.persistence.v1.`, method paths, descriptor names and peer-only routing. A Go import change must leave clients and authorisation working. | `pkg/proto/lobslaw/v1/lobslaw.proto`, `internal/grpcinterceptors/` |
| Cluster contracts | `lobslaw-rolling-v1`, all `lobslaw-data-v*` values and the protocol, required and supported headers. Old peers must negotiate the same contract. | `internal/dataformat/`, `internal/grpcinterceptors/data_format.go` |
| Portable files | `lobslaw-knowledge` and `lobslaw-skill-share`. Old archives and signed bundles must still open and verify. | `internal/archive/archive.go`, `internal/sharing/package.go` |
| Seeded records | `lobslaw-builtin-*` policy, deny, dream and session-prune IDs. Re-seeding must neither duplicate jobs nor remove existing rules. | `internal/node/wire_seeds.go`, `wire_compute.go` |
| Identity and state | Raft member IDs, hostnames, DNS SANs, operator CA identity, encryption keys, paths and ownership. A new container name must never imply a fresh node. | `pkg/mtls/operator_ca.go`, `internal/node/node.go`, `deploy/podman/lobslaw-local` |
| Browser continuity | `lobslaw_login`, `__Host-lobslaw-google`, push database, owner key, icon cache, audience lock and notifications. Old tabs and workers may outlive a release. | `internal/gateway/rest_web.go`, `internal/google/calendar/oauth.go`, `web/public/push-worker.js` |
| Trace correlation | The `lobslaw-turn:` and `lobslaw-span:` hash inputs derive stable IDs. Plan separate changes to displayed service names and attributes. | `internal/trace/otlp_sink.go` |

- [ ] Capture fixtures using the old binary for state, snapshots, archives, imported skills, certificates, persistent approvals, queued work and browser sessions. Verify both upgrade and rollback on disposable copies.
- [ ] Check for other identity-bearing values in hashes, signatures, token claims, metadata, leases, bucket keys and discovery messages. Document the reason for retained strings beside the relevant tests.
- [ ] Test old client → new server and new client → old server. Include unauthorised methods, persistence dispatch, leader change, snapshot restore, restart and a mixed cluster. Follow [rolling upgrades](ROLLING_UPGRADES.md) and [data migrations](DATA_MIGRATIONS.md) if any format must change.

## 3. Prepare the repository and release infrastructure

- [ ] Inventory GitHub remotes, forks, worktrees, branch rules, required checks, environments, runners, repository variables, webhooks, GitHub App installations, OIDC subject filters, badges and package access. Check external callers of workflows and actions.
- [ ] Prepare the change from `jmylchreest/lobslaw` to `jmylchreest/hob` as an in-place rename. Keep the old name unused. [GitHub documents redirects and exceptions](https://docs.github.com/en/repositories/creating-and-managing-repositories/renaming-a-repository), including action calls and Pages. Test clone, fetch, push, raw links, issues, PRs, releases and attachments separately.
- [ ] Decide which tags and module versions mark the boundary. Test a clean external Go consumer against the last old tag and first new tag. Check module proxy resolution, dependency bots, downstream imports and private mirrors. Never rewrite old tags to change their declared module.
- [ ] Review `.github/workflows/{test,lint,release,prune-images}.yml`, `.github/scripts/prune-images.py` and [.github/CONTAINERS.md](../../.github/CONTAINERS.md). Publishing and pruning derive package names from the repository. Establish explicit old and new targets and confirm permissions before the first push to renamed main.
- [ ] Protect rollback images, child manifests, attestations and pinned tags in both registries. Verify SHA, version, main and latest tag selection, visibility and pulls with deploy credentials. Dry-run retention logic against both package inventories before resuming deletion.
- [ ] Check model releases separately, including the MiniLM download in `test.yml`, mirrors, checksums, cache paths and offline installs. Verify existing release download links without republishing immutable assets.

## 4. Change source, tooling and installation

- [ ] Update `go.mod`, project imports, module examples, local replacements, workspace references and tooling. Change the managed Go prefix in `buf.gen.yaml`. Keep the protobuf package and source identity stable. Review `buf.yaml` and `buf.gen.web.yaml`, regenerate both languages and inspect the descriptor diff.
- [ ] Move `cmd/lobslaw` to `cmd/hob`. Update binary output, Make targets, link flags, cross-build names, CI artifacts, shell help, usage errors, version output and generated config. Exercise the old executable alias, including sandbox helper and relay re-exec.
- [ ] Review Go identifiers, comments, package docs, examples, tests, fixtures and snapshots. Check `.gitignore`, `.golangci.yml`, `lefthook.yml`, secret scanner paths, benchmark scripts, smoke checks, upgrade probes and startup rehearsal tooling. Preserve historical references in migration fixtures.
- [ ] Update the web package name and lockfile together, embedded console builds, asset metadata, app manifest, install prompts, icons, page titles, notifications, accessibility labels and screenshots. Check event producers and listeners together, including sign-out, chat completion and approvals.
- [ ] Test old and new web assets with the same origin, offline cache and push worker, including account switching. For a domain move, plan reauthentication, push re-enrolment, TLS, trusted origins, cookies and callback URLs independently.
- [ ] Update Slack command registration and the default slash prefix, Telegram bot descriptions and commands, Signal setup, webhooks, MCP client identification, GitHub App and Google OAuth settings. Verify callback and confirmation flows already in progress.
- [ ] Review embedded prompts, SOUL templates, demo data, bundled `lobslaw-core/remote-dispatch`, skill manifests and registry metadata. Preserve operator-authored identities, user content, installed package IDs and signatures.
- [ ] Trace logs, audit consumers, alerts, dashboards, OTLP service and `lobslaw.*` attributes. Support both generations of telemetry across the rollout.

## 5. Migrate configuration and deployments safely

- [ ] Define precedence for CLI flags, explicit paths, process environment, dotenv and discovered files. Test old-only, new-only, equal, conflicting and empty values. Report conflicts by key name without printing secrets. Refuse ambiguous state roots.
- [ ] Cover `LOBSLAW_CONFIG`, `LOBSLAW_ENV`, nested `LOBSLAW__*`, `LOBSLAW_PROVIDER_*`, `LOBSLAW_INIT_*`, model paths and key references. Check `pkg/config/{loader,dotenv,env_providers}.go`. Existing explicit `env:` references must still resolve.
- [ ] Check XDG and home configuration, `policy.d`, skills, plugins, audit, backups, workspaces, remote SSH keys and known hosts. Never silently initialise new state when an old path exists. Provide a dry run with source, destination, permissions and rollback steps.
- [ ] Keep the skill subprocess contract for `LOBSLAW_SKILL_*`, `LOBSLAW_STORAGE_*`, `LOBSLAW_CRED_*` and `LOBSLAW_INSTALL_PREFIX`. Check wrappers, help cache, egress ACLs, sandbox mount labels and `lobslaw_egress`. Verify a legacy skill receives only its permitted credentials.
- [ ] Update both Dockerfiles, entrypoints, tools image, Compose files, environment examples, health checks, init commands, aliases, network names and volume bindings. Preserve UID/GID 65532 and existing mounts under `/etc/lobslaw`, `/var/lobslaw` and `/lobslaw/usr/local`. Test the original Compose project name and volume IDs from a renamed checkout.
- [ ] Cover Podman launchers `lobslaw-local` and `lobslaw-antibot`, generated Quadlets and systemd units. Preserve `~/.local/share/lobslaw-local`, node identity and the memory key. Confirm the SIMD build path and AVX support. Prevent two services from opening the same state.
- [ ] Coordinate a separate **homelab** change. At sibling checkout `75a7444`, `namespaces/lobslaw/lobslaw.yaml` has two private-registry image references with digests and Keel annotations. Reconcile the live source of truth with the older Hermes path in `release.yml`. Verify both the certificate init image and application image.
- [ ] Review the Hermes service alias, peer DNS, ingress, StatefulSet selectors, PVCs, network policies, SOPS references, BuildKit, devboxes, registry mirrors, ARC runner labels, `ci-image-lobslaw.yml`, `helm-values/arc-lobslaw.yaml` and `scripts/ci/`. Keep namespace, services and volume identities where possible. Rehearse any namespace move separately.

### Parallel environment support

**Proposal for the transition.** Let operators upgrade the binary first and move one setting at a time. Both executable names should select the same settings. No changes to existing files are required for an old-only deployment running the new binary. An older binary still needs its old inputs for rollback.

#### Resolution rules

Apply source precedence to each logical setting before comparing spellings. Preserve each command's existing sources and timing. For settings that use all of them, the order is explicit flag, process environment, dotenv, TOML, default. A variable that selects the dotenv file must be available before that file is read.

| Inputs for the same setting | Proposed result |
|---|---|
| Only `LOBSLAW_CONFIG` or only `HOB_CONFIG` | Use the supplied path. Report legacy use once. |
| Both in the same source, identical values | Accept once and identify the redundant legacy name in migration diagnostics. |
| Both in the same source, different values | Reject the ambiguous setting with both names and the source. Never print the values. Keep the last good configuration on reload. |
| Process `LOBSLAW_CONFIG` and dotenv `HOB_CONFIG` | Use the process value. Reverse the spellings and the process still wins. |
| `--config` and either spelling in the environment | Use the flag, including before a subcommand. Do not manufacture a conflict by exporting the flag as an old variable. |
| Different provider fields under different prefixes | Merge by normalised label and field. An endpoint supplied under one name and a model under the other both survive. |
| Empty value | Track presence separately from content. Retain the setting's existing empty-value semantics. An intentional empty value must never resurrect a lower-priority credential. |

#### Implementation work

- [ ] Inventory **inputs**, **secret references**, **subprocess outputs**, **launcher settings** and **private helper variables** separately. Give each public setting a canonical name, legacy alias, source list and empty-value rule. Use a shared Go resolver over source snapshots. Avoid copying every `LOBSLAW_*` variable into `os.Environ`.
- [ ] Handle bootstrap and offline commands first. Audit `cmd/lobslaw/{dispatch,main,init,offline_store,login,doctor,cluster,data,backup,archive}.go`. Global flags currently travel through the environment, logging flags are read before dotenv, and subcommands can bypass node startup. Preserve explicit logging overrides, context selection, config paths and offline memory-key fallback.
- [ ] Resolve `HOB_ENV` and `LOBSLAW_ENV` before parsing dotenv. In `pkg/config/dotenv.go`, preserve process versus file provenance before the existing per-name `os.Setenv` merge loses it. Do not load a second file from another config root to fill missing secrets.
- [ ] In `pkg/config/loader.go`, normalise both `HOB__SECTION__KEY` and `LOBSLAW__SECTION__KEY` through the existing section mapping before applying one overlay. Preserve same-prefix collision errors, type validation and `SkipEnv`. Use the same logic on reload.
- [ ] In `pkg/config/env_providers.go`, parse both provider prefixes through the existing label and field parser. Compare duplicate fields after label normalisation. Preserve unknown-field rejection and TOML field merging. Check generated names against the reserved provider namespace.
- [ ] Keep explicit `env:NAME` references literal in `pkg/config/secret.go` and other secret providers. For example, `env:LOBSLAW_MEMORY_KEY` still requires that exact variable. To rename it, update the reference and the supplied key name together, preserving the key bytes. Keep the old binding available to old binaries. Apply alias lookup to application-owned implicit defaults only.
- [ ] Update `init` to accept both input families and generate matching TOML and dotenv names for fresh installations. Check `LOBSLAW_<LABEL>_API_KEY` and `LOBSLAW_MEMORY_KEY` together. Never rotate keys, overwrite operator files or run initialisation as a migration step.
- [ ] Resolve Compose interpolation, Podman scripts, Quadlet generation, CI and homelab settings at their respective boundaries. Render and inspect the resulting environment and mounts. A launcher must not inject conflicting defaults or blank credentials. Preserve the distinction between shell `-` and `:-` for the embedding model. Check that the debug listener stays off by default.
- [ ] Keep legacy skill output names working. If exposing new names, derive both sets from the same authorised values in `internal/skills/invoker.go` after filtering. Update redaction and allowlists first. Keep private sandbox file descriptors, relay authentication and test switches out of the public alias list.
- [ ] Provide name-only migration diagnostics in `doctor` for legacy inputs, conflicts and unresolved references. Deduplicate startup warnings, keep machine-readable stdout stable and avoid logging secret values, file contents or credential-bearing URLs.

#### Release gates

- [ ] **Bridge release.** Ship readers before switching templates. Run table-driven tests for the matrix above in both input orders, mixed-case provider labels, nested overrides, malformed names, empty settings, `SkipEnv`, reload and flags on both sides of a subcommand. Verify old-only, new-only and mixed deployments with the same disposable state.
- [ ] **Default switch.** After all readers understand both names, switch new examples and generated files. Exercise a real Compose render, Podman launch, operator login, offline backup and restore, a legacy skill and an account-scoped credential. Verify rollback using the preserved old configuration and image.
- [ ] **Retirement.** Suggested minimum support is two stable releases and 90 days after the default switch, whichever is longer. Publish dates and replacements. Require a clean deployment inventory and an expired rollback window before removing input aliases. Decide separately when legacy skill outputs, explicit secret bindings and CLI aliases can retire. Stable protocol and data identifiers have no expiry tied to this window.

## 6. Documentation and optional Colophon site

- [ ] Refresh the root README, roadmap, [operator index](../user/), [developer index](README.md), deploy guides, example commands, CI URLs, diagrams and web help. Include a searchable “formerly Lobslaw” migration page with old and new paths side by side. Preserve historical documents, decision IDs and original release notes.
- [ ] Test links embedded in released clients, especially the sign-in and Calendar pointers under `docs/docs/`. Keep a durable destination through the repository and any domain changes. Check bookmarks, support replies and external installation guides.
- [ ] Decide whether to adopt [Colophon](https://github.com/jmylchreest/colophon/tree/v0.0.40). Keep `docs/user` as the only manual source. Exclude developer notes, archive, compatibility pointers and AIDE data. Review public Markdown bodies, comments, examples, search indexes and generated assets before publishing.

### Colophon feasibility check

A temporary build using Colophon **v0.0.40** rendered **57 manual pages** from the proposed documentation layout at `bc1c15bc` on `chore/archive-legacy-docs`. The trial assumes the operator guides have moved from `docs/docs/` into `docs/user/` and the two compatibility pointers are in place. A lexical search for `operator credentials` returned the expected guide. Two staging changes were necessary. Neither has been applied to the repository.

1. `GETTING_STARTED.md` and `getting-started/index.md` both resolve to `getting-started`. Give the single-host walkthrough the frontmatter value `docs.slug: getting-started/single-host` using a nested YAML mapping. Keep the section index at its existing address.
2. Rewrite eight links that leave the manual for developer guides, the Compose example and `web/HEARTH.md` to absolute GitHub blob or tree URLs in the staged copy. Preserve fragments and use the matching branch or release tag. Keep relative links between manual pages.

For a local trial, copy `docs/user` into an empty staging directory under the same path, apply the two changes there and put this in `colophon.yaml` at its root.

```yaml
sites:
  - id: hob
    title: Hob
    base_url: http://localhost:8080
    theme: press
    search: lexical
    documentation:
      directory: docs/user
      versions: ["preview"]
```

- [ ] Run `colophon build` and `colophon search "operator credentials" --docs-version preview --json`. Assert the expected page set in `public/docs/v/preview/manifest.json`. An older local binary completed with zero manual pages, so exit status alone is insufficient.
- [ ] Check anchor links, page titles, navigation order, GitHub alerts, code and diagrams, mobile layout, keyboard navigation, canonical URLs and search. Check home and deep links under the intended hosting prefix.
- [ ] Choose latest-only or [Git-backed editions](https://github.com/jmylchreest/colophon/blob/v0.0.40/docs/manual-authoring.md). Start with tags containing the new layout or supply a tested mapping for older sources. Pin the generator and verify the build in PRs without publish credentials.
- [ ] Select the hostname, hosting provider, DNS, certificate and rollback artifact. GitHub Pages was disabled at inventory time. Deploy only from a protected release or branch after reviewing a preview. Test redirects and rollback before switching in-app links.

## 7. Rehearse, cut over and close

- [ ] Run `make proto-lint proto-breaking proto-web-check`, `make lint`, `make test`, `make test-no-web`, `make web-check` and `make smoke` in their supported environments. Re-run the CI matrix, web browser and PWA tests, rolling baselines and container retention unit tests. Check clean regeneration and a fresh clone.
- [ ] Test a new installation, upgrade from the last old build and recovery on isolated copies for CLI, Compose, rootless Podman and the three-node deployment. Verify users, credentials, approvals, schedules, skills, model availability, backups and one successful turn through each supported channel.
- [ ] Before cutover, pause automated rollout and pruning, verify backup restoration and pin both deployed images. Record old refs, digests, configuration and a rollback owner. Rename the repository, refresh remotes, publish and pull the new artifacts, then canary one node before advancing peers.
- [ ] Stop on a fresh-state prompt, cluster identity mismatch, repeated tasks, access changes, missing data, failed pulls or failed callbacks. Restore the known-good deployment refs and configuration against a compatible contract. Follow the tested recovery plan if any state changed. Verify cluster health before resuming automation.
- [ ] Publish release notes, the compatibility window and operator instructions. Test legacy links and installations again from outside the build environment. Monitor errors, pull failures and legacy alias use. Retire aliases only after the agreed criteria are met and a separate review.
- [ ] Repeat the inventory. Attach a list of retained strings with rationale and test evidence, update this checklist and close follow-ups in each repository.
