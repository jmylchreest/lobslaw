package node

import (
	"context"
	"fmt"
	"net"
	"time"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/egress"
	"github.com/jmylchreest/lobslaw/internal/gateway"
	"github.com/jmylchreest/lobslaw/internal/mailbox"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/singleton"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/config"
)

// emailLeaseName is the email channel's lease: one node polls the mailbox, so two never race to answer it.
const emailLeaseName = "singleton/email"

// emailLeaseTTL bounds how long a node that stopped heartbeating keeps the mailbox from every other node.
const emailLeaseTTL = 30 * time.Second

// emailStopWait bounds how long shutdown waits for the poller to stop and release its lease.
const emailStopWait = 10 * time.Second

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
