package node

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"runtime/pprof"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"google.golang.org/grpc"

	"github.com/jmylchreest/lobslaw/internal/gateway"
	"github.com/jmylchreest/lobslaw/pkg/config"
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
		n := gatewayFailureNode(t, logger)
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

// Start must join profile capture on every return, not only when its ctx is cancelled.
func TestStartJoinsProfileCaptureWhenTheGatewayFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mounted := make(chan struct{})
		release := make(chan struct{})
		logger := slog.New(&delayedGatewayHandler{
			Handler: slog.NewTextHandler(io.Discard, nil),
			mounted: mounted,
			release: release,
		})
		n := gatewayFailureNode(t, logger)
		dir := filepath.Join(t.TempDir(), "profiles")
		n.cfg.NodeID = "alpha"
		n.cfg.Debug.ProfileCapture = config.ProfileCaptureConfig{Dir: dir, Every: time.Hour}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		releaseEgressOnCleanup(t)
		go func() { done <- n.Start(ctx) }()
		<-mounted
		synctest.Wait() // capture is now waiting out its first gap
		close(release)
		if err := <-done; err == nil {
			t.Fatal("Start returned nil after the gateway failed to bind")
		}
		stillRunning := goroutineRunning(t, "cpuprofile.(*Capturer).Run")
		_ = n.Shutdown(context.Background())

		info, err := os.Stat(dir)
		if err != nil {
			t.Fatalf("Start did not launch profile capture: %v", err)
		}
		if info.Mode().Perm() != 0o700 {
			t.Errorf("capture dir mode = %v, want 0700", info.Mode().Perm())
		}
		if stillRunning {
			t.Error("Start returned with profile capture still running")
		}
	})
}

// gatewayFailureNode is the least of a Node that Start runs, with a gateway that cannot bind.
func gatewayFailureNode(t *testing.T, logger *slog.Logger) *Node {
	t.Helper()
	webhook, err := gateway.NewWebhookHandler(gateway.WebhookConfig{
		Name:         "test",
		SharedSecret: "test-secret",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return &Node{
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
}

// goroutineRunning reports whether any goroutine's stack holds fn.
func goroutineRunning(t *testing.T, fn string) bool {
	t.Helper()
	var stacks bytes.Buffer
	if err := pprof.Lookup("goroutine").WriteTo(&stacks, 1); err != nil {
		t.Fatal(err)
	}
	return bytes.Contains(stacks.Bytes(), []byte(fn))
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
