//go:build integration

package node

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/jmylchreest/lobslaw/internal/egress"
	"github.com/jmylchreest/lobslaw/internal/tools"
	"github.com/jmylchreest/lobslaw/pkg/config"
)

func TestWireEgressRemoteRanges(t *testing.T) {
	upstream := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "remote service")
	}))
	upstream.Start()
	_, port, err := net.SplitHostPort(upstream.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	n := &Node{log: slog.New(slog.DiscardHandler)}
	n.cfg.Remotes = []config.RemoteConfig{{Name: "dev", Host: "127.0.0.1"}, {Name: "v6", Host: "::1"}}
	n.cfg.Compute.Providers = []config.ProviderConfig{{Endpoint: "http://localhost"}, {Endpoint: "http://127.0.0.1"}}
	if err := n.wireEgress(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		egress.SetActiveProvider(nil)
		if err := n.egressProvider.Stop(context.Background()); err != nil {
			t.Error(err)
		}
	})

	for _, role := range []string{"fetch_url", "artifact", "llm"} {
		for _, host := range []string{"127.0.0.1", "localhost"} {
			for _, targetPort := range []string{"22", "80", "443", "8123", port} {
				t.Run(role+"/"+net.JoinHostPort(host, targetPort), func(t *testing.T) {
					resp, err := n.egressProvider.For(role).HTTPClient().Get("http://" + net.JoinHostPort(host, targetPort))
					if err != nil {
						t.Fatal(err)
					}
					defer func() { _ = resp.Body.Close() }()
					if resp.StatusCode != http.StatusProxyAuthRequired {
						t.Errorf("status = %d, want proxy refusal before dial", resp.StatusCode)
					}
				})
			}
		}
	}

	for _, host := range []string{"127.0.0.1", "localhost"} {
		t.Run("fetch_url CONNECT/"+host, func(t *testing.T) {
			resp, err := n.egressProvider.For("fetch_url").HTTPClient().Get("https://" + net.JoinHostPort(host, port))
			if resp != nil {
				_ = resp.Body.Close()
			}
			if !errors.Is(err, egress.ErrProxyRefused) {
				t.Fatalf("HTTPS error = %v, want proxy refusal", err)
			}
		})
	}

	t.Run("remote SSH tunnel", func(t *testing.T) {
		_, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		signer, err := ssh.NewSignerFromKey(key)
		if err != nil {
			t.Fatal(err)
		}
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = listener.Close() }()
		serverConfig := &ssh.ServerConfig{NoClientAuth: true}
		serverConfig.AddHostKey(signer)
		serverResult := make(chan error, 1)
		go func() {
			conn, err := listener.Accept()
			if err != nil {
				serverResult <- err
				return
			}
			defer func() { _ = conn.Close() }()
			server, _, _, err := ssh.NewServerConn(conn, serverConfig)
			if server != nil {
				_ = server.Close()
			}
			serverResult <- err
		}()
		address := listener.Addr().String()
		conn, err := n.egressProvider.For(tools.RemoteEgressRole("dev")).DialContext(t.Context(), address)
		if err != nil {
			t.Fatalf("remote tunnel refused: %v", err)
		}
		defer func() { _ = conn.Close() }()
		client, _, _, err := ssh.NewClientConn(conn, address, &ssh.ClientConfig{User: "dev", HostKeyCallback: ssh.FixedHostKey(signer.PublicKey())})
		if err != nil {
			t.Fatalf("SSH handshake through proxy: %v", err)
		}
		_ = client.Close()
		if err := <-serverResult; err != nil {
			t.Fatalf("SSH server handshake: %v", err)
		}
	})
}
