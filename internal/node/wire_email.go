package node

import (
	"context"
	"fmt"
	"net"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/egress"
	"github.com/jmylchreest/lobslaw/internal/gateway"
	"github.com/jmylchreest/lobslaw/internal/mailbox"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/singleton"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/config"
	"github.com/jmylchreest/lobslaw/pkg/crypto"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// emailLeaseName is the email channel's lease: one node polls the mailbox, so two never race to answer it.
const emailLeaseName = "singleton/email"

// emailLeaseTTL bounds how long a node that stopped heartbeating keeps the mailbox from every other node.
const emailLeaseTTL = 30 * time.Second

// emailStopWait bounds how long shutdown waits for the poller to stop and release its lease.
const emailStopWait = 10 * time.Second

const (
	// emailOutboxOwner and emailOutboxKind mark the email outbox's records in integration state.
	emailOutboxOwner = "gateway/email"
	emailOutboxKind  = "email-outbox"
	// emailOutboxLifetime is far enough ahead that the reaper never deletes a slot, so a slot's revision only rises and an old one can never match again.
	emailOutboxLifetime = 100 * 365 * 24 * time.Hour
)

// emailOutbox keeps the email outbox in encrypted integration state, whose compare-and-swap the leader decides, so a stale read cannot claim a slot.
type emailOutbox struct{ store *memory.IntegrationStateStore }

func (o emailOutbox) Load(ctx context.Context, slot string) ([]byte, uint64, error) {
	rec, err := o.store.Get(ctx, emailOutboxOwner+"/"+slot)
	if memory.IsCredentialNotFound(err) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	return rec.Data, rec.Revision, nil
}

func (o emailOutbox) Swap(ctx context.Context, slot string, revision uint64, value []byte) error {
	return o.store.Save(ctx, &lobslawv1.IntegrationStateRecord{
		Id: emailOutboxOwner + "/" + slot, Owner: emailOutboxOwner, Kind: emailOutboxKind, Data: value,
		ExpiresAt: timestamppb.New(time.Now().Add(emailOutboxLifetime)), Revision: revision,
	})
}

// emailChannel polls the mailbox while this node holds the channel's lease.
type emailChannel struct {
	hold func(context.Context) error
	stop context.CancelFunc
	done chan struct{}
}

// wireEmail builds the email handler and the leased poller that feeds it.
func (n *Node) wireEmail(ch config.GatewayChannelConfig, runner turn.Runner) error {
	password, err := n.resolveChannelSecret(ch.PasswordRef)
	if err != nil {
		return fmt.Errorf("password_ref: %w", err)
	}
	username := ch.Username
	if username == "" {
		username = ch.Address
	}
	dial := func(ctx context.Context, addr string) (net.Conn, error) {
		return egress.For(egress.EmailRole).DialContext(ctx, addr)
	}
	imapCfg := mailbox.IMAPConfig{Addr: ch.IMAPAddr, Username: username, Password: password, Mailbox: ch.Mailbox, Dial: dial}
	smtpCfg := mailbox.SMTPConfig{Addr: ch.SMTPAddr, Username: username, Password: password, From: ch.Address, Dial: dial}
	var channelState gateway.ChannelStateStore
	if n.raft != nil && n.store != nil {
		channelState = memory.NewChannelStateService(n.raft, n.store)
	}
	var outbox gateway.EmailOutboxStore
	switch {
	case n.integrationState != nil && n.cfg.MemoryKey != (crypto.Key{}):
		outbox = emailOutbox{store: n.integrationState}
	case channelState != nil:
		n.log.Warn("email: no memory key; replies waiting for a retry are kept only in this node's memory")
	}
	h, err := gateway.NewEmailHandler(gateway.EmailConfig{
		Address:              ch.Address,
		TrustedAuthservIDs:   ch.TrustedAuthservIDs,
		TrustedSenderDomains: ch.TrustedSenderDomains,
		UserScopes:           ch.UserScopes,
		Open: func(ctx context.Context) (gateway.EmailSource, error) {
			m, err := mailbox.DialIMAP(ctx, imapCfg)
			if err != nil {
				return nil, err
			}
			return m, nil
		},
		Send:              func(ctx context.Context, r mailbox.Reply) (string, error) { return mailbox.Send(ctx, smtpCfg, r) },
		PollInterval:      ch.PollInterval,
		Roles:             n.resolveUserRoles,
		Identity:          n.identityResolver(),
		DefaultBudget:     compute.FromComputeConfig(n.cfg.Compute),
		TeamRouter:        n.teamRouterOrNil(),
		Notices:           n.notices,
		Leaser:            n.newSessionLeaser(),
		Sessions:          n.newSessionStore(),
		Compactor:         n.newSessionCompactor(),
		Conversation:      n.conversationConfig(),
		QueueMode:         gateway.ParseQueueMode(n.cfg.Gateway.QueueMode),
		QueueDebounce:     n.cfg.Gateway.QueueDebounce,
		RelatednessJudge:  n.newRelatednessJudge(),
		QueueBurstWindow:  n.cfg.Gateway.QueueBurstWindow,
		QueueBurstReset:   n.cfg.Gateway.QueueBurstReset,
		HardTimeout:       n.cfg.Gateway.HardTimeout,
		Soul:              n.soulProvider,
		SessionGrants:     n.sessionGrantsView(),
		CommandAuthorizer: n.commandAuthorizerOrNil(),
		ChannelState:      channelState,
		Outbox:            outbox,
		Logger:            n.log.With("channel", "email"),
	}, runner)
	if err != nil {
		return err
	}
	ec := &emailChannel{}
	if n.raft == nil || n.store == nil {
		// One node, no cluster: nothing to coordinate with.
		ec.hold = func(ctx context.Context) error {
			return singleton.Run(ctx, ownedGate{}, emailLeaseName, n.log, h.Serve)
		}
	} else {
		lg := singleton.NewLeaseGate(emailLeaseName, signalLessor{memory.NewLeaseService(n.raft, n.store, memory.LeaseConfig{
			NodeID: n.cfg.NodeID,
			TTL:    emailLeaseTTL,
			Logger: n.log,
		})}, emailLeaseTTL, n.log)
		ec.hold = func(ctx context.Context) error { return lg.Hold(ctx, n.log, h.Serve) }
	}
	n.email = ec
	return nil
}

// startEmail polls the mailbox for as long as this node holds the channel's lease.
func (n *Node) startEmail(ctx context.Context) {
	ec := n.email
	if ec == nil {
		return
	}
	ctx, ec.stop = context.WithCancel(ctx)
	ec.done = make(chan struct{})
	go func() {
		defer close(ec.done)
		if err := ec.hold(ctx); err != nil && ctx.Err() == nil {
			n.log.Error("email channel stopped", "err", err)
		}
	}()
}

// stopEmail stops the poller and waits for its lease to be released, before shutdown takes raft away.
func (n *Node) stopEmail() {
	ec := n.email
	if ec == nil || ec.stop == nil {
		return
	}
	ec.stop()
	select {
	case <-ec.done:
	case <-time.After(emailStopWait):
		n.log.Warn("email poller did not stop in time; its lease will lapse", "waited", emailStopWait)
	}
}
