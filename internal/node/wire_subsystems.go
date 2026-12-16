package node

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/jmylchreest/lobslaw/internal/clawhub"
	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/discovery"
	"github.com/jmylchreest/lobslaw/internal/grpcinterceptors"
	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/oauth"
	"github.com/jmylchreest/lobslaw/internal/plan"
	"github.com/jmylchreest/lobslaw/internal/policy"
	"github.com/jmylchreest/lobslaw/internal/scheduler"
	"github.com/jmylchreest/lobslaw/internal/skills"
	"github.com/jmylchreest/lobslaw/internal/soul"
	"github.com/jmylchreest/lobslaw/internal/storage"
	storagelocal "github.com/jmylchreest/lobslaw/internal/storage/local"
	storagenfs "github.com/jmylchreest/lobslaw/internal/storage/nfs"
	storagerclone "github.com/jmylchreest/lobslaw/internal/storage/rclone"
	"github.com/jmylchreest/lobslaw/pkg/auth"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// Each stage method below is registered in nodeWireStages (wire.go)
// with a matching gate predicate. They run in slice order, so a
// stage that consumes another's output (e.g. wireScheduler reads
// n.raft set by wireRaftStage) MUST appear later. Cross-stage state
// flows through Node fields — never returned from the stage func.

// wireRaftStage adapts the existing wireRaft helper to the stage
// signature. The advertise address comes from n.advertise, set by
// New's pre-stage assembly.
func (n *Node) wireRaftStage() error {
	return n.wireRaft(n.advertise)
}

// wirePolicyService registers the gRPC PolicyService backed by raft.
// PolicyService reads from the local replica and writes via raft.Apply.
// It answers from the node's own evaluating engine, so SyncRules and
// Evaluate include the in-memory defaults and registered conditions
// the node enforces, not just the stored rules.
func (n *Node) wirePolicyService() error {
	n.policySvc = policy.NewServiceWithEngine(n.raft, n.ensurePolicyEngine())
	lobslawv1.RegisterPolicyServiceServer(n.server, n.policySvc)
	return nil
}

// ensurePolicyEngine returns the node's single evaluating engine,
// creating it over the local store on first use. Both the policy
// service and compute wiring take it from here, whichever runs first.
func (n *Node) ensurePolicyEngine() *policy.Engine {
	if n.policyEngine == nil {
		n.policyEngine = policy.NewEngine(n.store, n.log)
	}
	return n.policyEngine
}

// wireMemoryService registers the gRPC MemoryService.
func (n *Node) wireMemoryService() error {
	n.memorySvc = memory.NewService(n.raft, n.store, n.log)
	lobslawv1.RegisterMemoryServiceServer(n.server, n.memorySvc)
	return nil
}

// wireSessionService registers the gRPC SessionService — read-only
// transcript browsing for an operator who is not on the node.
//
// Skipped when there is no store, rather than registered against
// nothing: a service that answers every call with "not wired" is worse
// than an unimplemented one, because a client cannot tell it from an
// empty cluster.
func (n *Node) wireSessionService() error {
	if n.raft == nil || n.store == nil {
		n.log.Debug("session service: no local store; not registering")
		return nil
	}
	svc := memory.NewSessionService(n.raft, n.store, memory.SessionConfig{
		MaxMessages: n.cfg.Gateway.SessionMaxMessages,
	})
	lobslawv1.RegisterSessionServiceServer(n.server, memory.NewSessionRPC(svc))
	return nil
}

// wireIdentityService registers the gRPC IdentityService — repointing
// a principal without stopping the cluster.
//
// Skipped when there is no store, for the same reason SessionService
// is: a service that answers every call with "not wired" cannot be
// told from one that found nothing to move.
func (n *Node) wireIdentityService() error {
	if n.raft == nil || n.store == nil {
		n.log.Debug("identity service: no local store; not registering")
		return nil
	}
	lobslawv1.RegisterIdentityServiceServer(n.server, memory.NewIdentityRPC(n.raft, n.store))
	return nil
}

// wireUserPrefs constructs the per-user preferences service. Reads
// are local; writes go through raft. Solo deployments seed an
// "owner" record from operator config; team deployments add records
// at runtime via a future user_bind builtin.
func (n *Node) wireUserPrefs() error {
	n.userPrefsSvc = memory.NewUserPrefsService(n.raft, n.store)
	return nil
}

// wireCredentials constructs the encrypted credentials service +
// the in-memory OAuth device-flow tracker. Both ride on the
// already-wired raft + store. The cluster MemoryKey doubles as the
// token-encryption key (see DESIGN.md "credentials encryption" —
// one master secret, not two).
func (n *Node) wireCredentials() error {
	cs, err := memory.NewCredentialService(n.raft, n.store, n.cfg.MemoryKey)
	if err != nil {
		return fmt.Errorf("credentials service: %w", err)
	}
	n.credentialSvc = cs
	n.integrationState = memory.NewIntegrationStateStore(n.raft, n.store, n.cfg.MemoryKey)
	n.oauthTracker = oauth.NewTracker(n.log)
	providers, err := n.resolveOAuthProviders()
	if err != nil {
		return fmt.Errorf("oauth providers: %w", err)
	}
	n.oauthProviders = providers
	return nil
}

// wireSoulRaft constructs the raft-backed soul tune service + the
// Adjuster. The FSM change hook fires the goroutine-deferred refresh
// (see fsm.go callback contract for why deferring matters).
func (n *Node) wireSoulRaft() error {
	loadedSoul := n.soul.Load()
	soulTuneSvc := memory.NewSoulTuneService(n.raft, n.store)
	n.soulTuneSvc = soulTuneSvc
	lobslawv1.RegisterSoulTuneServiceServer(n.server, &soulTuneServer{n: n})
	adj, err := soul.NewAdjuster(soul.AdjusterConfig{
		Soul:  loadedSoul,
		Store: newRaftSoulTuneStore(soulTuneSvc),
	})
	if err != nil {
		return fmt.Errorf("load soul overlay: %w", err)
	}

	n.soulAdjuster = adj
	n.fsm.SetSoulTuneChangeCallback(func() {
		// See fsm.go callback contract: under f.mu, must not take
		// any user-side lock the mutator might hold across raft.Apply.
		// Goroutine indirection avoids the soul-mu vs fsm-mu deadlock.
		go func() {
			if rerr := adj.RefreshTune(context.Background()); rerr != nil {
				n.log.Warn("soul: refresh tune from FSM apply failed", "err", rerr)
			}
		}()
	})
	return nil
}

// wireBots constructs the raft-backed bot registry and adopts any
// unowned records onto the unique [[user]] with role:operator. None
// or more than one operator leaves those records inaccessible.
func (n *Node) wireBots() error {
	n.botSvc = memory.NewBotService(n.raft, n.store)
	state, err := n.store.ContractState()
	if err != nil {
		return err
	}
	if state.Active < 2 {
		return nil
	}
	var operatorIDs []string
	for _, u := range n.cfg.Users {
		if slices.Contains(u.Roles, identity.RoleOperator) {
			operatorIDs = append(operatorIDs, u.ID)
		}
	}
	owner := identity.UniqueOperator(operatorIDs)
	if owner.IsZero() {
		list, err := n.botSvc.List(context.Background())
		if err != nil {
			return fmt.Errorf("list bots: %w", err)
		}
		for _, rec := range list {
			if strings.TrimSpace(rec.GetOwner()) == "" {
				n.log.Warn("bots: unowned record left inaccessible; need exactly one [[user]] with role:operator",
					"bot", rec.GetId(), "operators", len(operatorIDs))
			}
		}
		return nil
	}
	// Adoption applies through raft, so it runs after leadership in
	// Start. Doing it here failed the whole boot with "no leader
	// elected" whenever the store held an unowned record.
	n.botOwner = owner
	return nil
}

// wirePlanService registers the gRPC PlanService for commitment +
// task management. Reads hit the local store; writes propagate via
// raft.
func (n *Node) wirePlanService() error {
	n.planSvc = plan.NewService(n.raft, 0)
	n.planSvc.SetWatchReachable(n.commitmentReachable)
	lobslawv1.RegisterPlanServiceServer(n.server, n.planSvc)
	return nil
}

// wireScheduler builds the scheduler + registers the dream / session-
// prune / research handlers that depend on memorySvc + scheduler
// being present. Start is called from Node.Run, not here.
func (n *Node) wireScheduler() error {
	handlers := scheduler.NewHandlerRegistry()
	sched, err := scheduler.NewScheduler(scheduler.Config{
		NodeID:         n.cfg.NodeID,
		Logger:         n.log,
		Background:     n.background,
		HoldCommitment: n.holdBotCommitment,
	}, n.raft, handlers)
	if err != nil {
		return fmt.Errorf("scheduler: %w", err)
	}
	n.scheduler = sched
	n.registerDreamHandler()
	n.registerSessionPruneHandler()
	// registerResearchHandler is deliberately NOT called here. It
	// requires n.agent + n.memorySvc + n.toolRegistry, which the
	// compute stage wires later. wireCompute calls it after agent
	// construction (alongside registerAgentTurnHandlers).
	return nil
}

// wireStorageStage constructs the storage manager + service when
// FunctionStorage is enabled (gate composes raft + storage). The
// FSM storage-change hook drives Reconcile on every replicated edit.
func (n *Node) wireStorageStage() error {
	mgr := storage.NewManager()
	svc, err := storage.NewService(storage.ServiceConfig{
		Raft:    n.raft,
		Store:   n.store,
		FSM:     n.fsm,
		Manager: mgr,
		Factories: map[string]storage.BackendFactory{
			"local":  storagelocal.Factory,
			"nfs":    storagenfs.Factory,
			"rclone": storagerclone.Factory(n.resolveChannelSecret),
		},
		Logger: n.log,
	})
	if err != nil {
		return fmt.Errorf("storage: %w", err)
	}
	n.storageMgr = mgr
	n.storageSvc = svc
	lobslawv1.RegisterStorageServiceServer(n.server, svc)
	n.storageChanges = make(chan struct{}, 1)
	n.fsm.SetStorageChangeCallback(func() {
		select {
		case n.storageChanges <- struct{}{}:
		default:
		}
	})
	return nil
}

// wireSkills constructs the skill registry + invoker + adapter.
// Constructed regardless of whether storage is on this node — an
// empty registry means "no skills" not "skill subsystem broken."
// Registry.Watch is deferred to Node.Start so the storage mount
// can be registered first.
func (n *Node) wireSkills() error {
	n.skillRegistry = skills.NewRegistry(n.log)
	n.skillRegistry.SetBuiltinGuard(n.isBuiltinTool)
	cfg := skills.InvokerConfig{
		Registry:            n.skillRegistry,
		Storage:             n.storageMgr,
		Mounts:              n.mountResolver,
		ProxyURL:            n.subprocessProxyURL,
		BinaryInstallPrefix: n.cfg.Security.BinaryInstallPrefix,
	}
	if n.credentialSvc != nil {
		cfg.Credentials = newCredentialIssuerAdapter(n.credentialSvc, func(name string) (oauth.ProviderConfig, bool) {
			p, ok := n.oauthProviders[name]
			return p, ok
		})
	}
	skillInvoker, err := skills.NewInvoker(cfg)
	if err != nil {
		return fmt.Errorf("skills invoker: %w", err)
	}
	adapter, err := skills.NewAgentAdapter(n.skillRegistry, skillInvoker)
	if err != nil {
		return fmt.Errorf("skills adapter: %w", err)
	}
	n.skillAdapter = adapter
	return nil
}

// isBuiltinTool reports whether name is registered as a builtin tool; read lazily so late registrations count.
func (n *Node) isBuiltinTool(name string) bool {
	if n.toolRegistry == nil {
		return false
	}
	t, ok := n.toolRegistry.Get(name)
	return ok && strings.HasPrefix(t.Path, compute.BuiltinScheme)
}

// wireClawhub wires retrieval only; all writes use the shared Raft staging path.
func (n *Node) wireClawhub() error {
	base := strings.TrimSpace(n.cfg.Security.ClawhubBaseURL)
	if base == "" {
		return nil
	}
	var verifier clawhub.BundleVerifier
	if n.skillVerifier != nil {
		verifier = n.skillVerifier
	}
	source, err := clawhub.NewShareSource(base, verifier)
	if err != nil {
		return err
	}
	n.clawhubSource = source
	if n.cfg.Security.ClawhubInstallMount != "" {
		n.log.Warn("clawhub_install_mount is retired; skill proposals are staged in Raft and no mount is written")
	}
	if n.cfg.Security.ClawhubAutoEmitInstallRules {
		n.log.Warn("clawhub_auto_emit_install_rules is retired; staged skills require explicit operator policy and activation")
	}
	n.log.Info("clawhub: retrieval and proposal staging wired", "base", base)
	return nil
}

// wireAuditStage adapts the existing wireAudit helper to the stage
// signature.
func (n *Node) wireAuditStage() error {
	return n.wireAudit(context.Background())
}

// wireSoulFallback runs after wireAuditStage (which is "always") to
// catch the case where wireSoulRaft didn't fire because this node
// has no raft stack. Compute-only nodes use the cluster overlay;
// a standalone node can read its baseline but cannot persist tuning.
func (n *Node) wireSoulFallback() error {
	if n.soulAdjuster != nil {
		return nil
	}
	adj, err := soul.NewAdjuster(soul.AdjusterConfig{
		Soul:      n.soul.Load(),
		Store:     &remoteSoulTuneStore{n: n},
		DeferLoad: true,
	})
	if err != nil {
		return fmt.Errorf("construct remote soul adjuster: %w", err)
	}
	n.soulAdjuster = adj
	return nil
}

// wireComputeStage adapts the existing wireCompute helper.
func (n *Node) wireComputeStage() error {
	return n.wireCompute()
}

// wireAuthStage builds the JWT validator when the config declares a
// validation method (HS256 secret or JWKS URL). Without one the
// validator stays nil and channels run anonymous-with-default-scope.
func (n *Node) wireAuthStage() error {
	authCfg := auth.Config{
		Issuer:     n.cfg.Auth.Issuer,
		AllowHS256: n.cfg.Auth.AllowHS256,
		JWKSURL:    n.cfg.Auth.JWKSURL,
	}
	if n.cfg.Auth.AllowHS256 {
		secret, err := n.resolveAPIKey(n.cfg.Auth.JWTSecretRef)
		if err != nil {
			return fmt.Errorf("auth HS256 secret: %w", err)
		}
		authCfg.HS256Secret = secret
	}
	v, err := auth.NewValidator(authCfg)
	if err != nil {
		return fmt.Errorf("auth validator: %w", err)
	}
	n.jwtValidator = v
	return nil
}

// wireGatewayStage adapts the existing wireGateway helper.
func (n *Node) wireGatewayStage() error {
	return n.wireGateway()
}

// wireDiscoveryStage registers the NodeService + builds the discovery
// client. Always runs — even nodes that don't host raft expose
// ListPeers / Reload via NodeService (AddMember returns Unimplemented
// when raftMembership is nil).
func (n *Node) wireDiscoveryStage() error {
	var raftMembership discovery.RaftMembership
	if n.raft != nil {
		raftMembership = n.raft
	}
	n.discSvc = discovery.NewService(n.registry, n.localInfo, n.log, n.reloadSections, raftMembership)
	n.discSvc.SetMemberVerifier(func(ctx context.Context, addr string) error {
		conn, err := n.dialer()(ctx, addr)
		if err != nil {
			return err
		}
		defer func() { _ = conn.Close() }()
		return grpcinterceptors.VerifyDataPeer(ctx, conn, n.dataContract)
	})
	lobslawv1.RegisterNodeServiceServer(grpcinterceptors.PersistenceRegistrar{ServiceRegistrar: n.server}, n.discSvc)
	n.wireUpgradeService()
	n.discCli = discovery.NewClient(n.localInfo, n.registry, n.dialer(), n.log)
	return nil
}

// wireBroadcastStage spins up UDP auto-discovery when the operator
// turned it on. Constructed here; Start dispatches the goroutine so
// cancellation lines up with the lifecycle of the rest of the node.
func (n *Node) wireBroadcastStage() error {
	bc, err := discovery.NewBroadcaster(discovery.BroadcastConfig{
		Address:    n.cfg.BroadcastAddress,
		ListenAddr: n.cfg.BroadcastListenAddr,
		Interval:   n.cfg.BroadcastInterval,
		Local:      n.localInfo,
		Registry:   n.registry,
		Logger:     n.log,
	})
	if err != nil {
		return fmt.Errorf("broadcast setup: %w", err)
	}
	n.broadcaster = bc
	return nil
}
