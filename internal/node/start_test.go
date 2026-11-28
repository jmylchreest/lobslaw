package node

import (
	"context"
	"io"
	"log/slog"
	"net"
	"sync"
	"testing"
	"testing/synctest"

	"google.golang.org/grpc"

	"github.com/jmylchreest/lobslaw/internal/gateway"
)

func TestStartCancelledBeforeGatewayFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mounted := make(chan struct{})
		release := make(chan struct{})
		logger := slog.New(&delayedGatewayHandler{
			Handler: slog.NewTextHandler(io.Discard, nil),
			mounted: mounted,
			release: release,
		})
		webhook, err := gateway.NewWebhookHandler(gateway.WebhookConfig{
			Name:         "test",
			SharedSecret: "test-secret",
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		n := &Node{
			log:          logger,
			server:       grpc.NewServer(),
			listener:     &shutdownListener{closed: make(chan struct{})},
			shutdownOnce: make(chan struct{}),
			gatewaySrv: gateway.NewServer(gateway.RESTConfig{
				Addr:     "127.0.0.1:-1",
				Logger:   logger,
				Webhooks: []*gateway.WebhookHandler{webhook},
			}, nil),
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		releaseEgressOnCleanup(t)
		go func() { done <- n.Start(ctx) }()
		<-mounted
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("Start: %v", err)
		}
		synctest.Wait()
		// Release the gateway failure after Start has stopped receiving server results.
		close(release)
	})
}

type delayedGatewayHandler struct {
	slog.Handler
	mounted chan struct{}
	release chan struct{}
}

func (h *delayedGatewayHandler) Handle(ctx context.Context, record slog.Record) error {
	if record.Message == "gateway: webhook mounted" {
		close(h.mounted)
		<-h.release
	}
	return h.Handler.Handle(ctx, record)
}

type shutdownListener struct {
	closed chan struct{}
	once   sync.Once
}

func (l *shutdownListener) Accept() (net.Conn, error) {
	<-l.closed
	return nil, net.ErrClosed
}

func (l *shutdownListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *shutdownListener) Addr() net.Addr { return &net.TCPAddr{} }
