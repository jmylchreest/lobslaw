package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jmylchreest/lobslaw/internal/tools"
)

func handshakeClient(t *testing.T) *http.Client {
	t.Helper()
	var streams sync.Map
	return &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		phase, _, _ := strings.Cut(strings.TrimPrefix(req.URL.Path, "/"), "/")
		if req.Method == http.MethodGet {
			if phase == "headers" {
				<-req.Context().Done()
				return nil, req.Context().Err()
			}
			reader, writer := io.Pipe()
			streams.Store(phase, writer)
			go func() {
				if phase != "silent" {
					_, _ = fmt.Fprintf(writer, "event: endpoint\ndata: /%s/messages\n\n", phase)
				}
				<-req.Context().Done()
				_ = writer.CloseWithError(req.Context().Err())
			}()
			return &http.Response{StatusCode: http.StatusOK, Body: reader, Header: make(http.Header)}, nil
		}
		var frame Request
		if err := json.NewDecoder(req.Body).Decode(&frame); err != nil {
			return nil, err
		}
		result := ""
		switch frame.Method {
		case "initialize":
			if phase != "initialize" {
				result = `{"serverInfo":{"name":"fixture"}}`
			}
		case "tools/list":
			if phase != "list" {
				result = `{"tools":[{"name":"ping"}]}`
			}
		}
		if result != "" {
			writer, _ := streams.Load(phase)
			go func() {
				_, _ = fmt.Fprintf(writer.(*io.PipeWriter), "event: message\ndata: {\"id\":%v,\"result\":%s}\n\n", frame.ID, result)
			}()
		}
		return &http.Response{StatusCode: http.StatusAccepted, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
	})}
}

func TestLoaderHandshakeDeadline(t *testing.T) {
	for _, operation := range []string{"start", "add", "reconnect"} {
		for _, phase := range []string{"silent", "headers", "initialize", "list"} {
			t.Run(operation+"/"+phase, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					l := NewLoader(LoaderConfig{AllowRemote: true, Egress: &testEgress{client: handshakeClient(t)}})
					defer func() { _ = l.Close() }()
					l.declared["operator"] = ServerConfig{URL: "https://mcp.test/healthy"}
					cfg := ServerConfig{URL: "https://mcp.test/" + phase}
					if operation == "reconnect" {
						if err := l.AddServer(t.Context(), "slow", tools.MCPServerSpec{URL: "https://mcp.test/healthy"}); err != nil {
							t.Fatal(err)
						}
						l.servers["slow"].cfg = cfg
					}
					ctx, cancel := context.WithTimeout(t.Context(), 2*serverConnectTimeout)
					defer cancel()
					start := time.Now()
					done := make(chan error, 1)
					go func() {
						switch operation {
						case "start":
							done <- l.StartDirect(ctx, map[string]ServerConfig{"slow": cfg, "healthy": {URL: "https://mcp.test/healthy"}})
						case "add":
							done <- l.AddServer(ctx, "slow", tools.MCPServerSpec{URL: cfg.URL})
						case "reconnect":
							done <- l.reconnect(ctx, "slow")
						}
					}()
					synctest.Wait()
					if !l.mu.TryLock() {
						t.Error("handshake holds the catalogue mutex")
					} else {
						l.mu.Unlock()
						_ = l.ListTools()
						if err := l.NameFree("slow"); err == nil {
							t.Error("starting server's name was not reserved")
						}
					}
					err := <-done
					if operation == "start" {
						if err != nil || !l.Has("healthy.ping") {
							t.Fatalf("other server did not start: %v", err)
						}
					} else if !errors.Is(err, context.DeadlineExceeded) {
						t.Fatalf("handshake error: %v", err)
					}
					if elapsed := time.Since(start); elapsed != serverConnectTimeout {
						t.Errorf("handshake took %v, want %v", elapsed, serverConnectTimeout)
					}
					if l.Has("slow.ping") {
						t.Error("unavailable server still advertises tools")
					}
				})
			})
		}
	}
}

func TestLoaderHandshakeDeadlineLeavesStreamAlive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := NewLoader(LoaderConfig{AllowRemote: true, Egress: &testEgress{client: handshakeClient(t)}})
		defer func() { _ = l.Close() }()
		if err := l.StartDirect(t.Context(), map[string]ServerConfig{"healthy": {URL: "https://mcp.test/healthy"}}); err != nil {
			t.Fatal(err)
		}
		if !l.Has("healthy.ping") {
			t.Fatal("server did not start")
		}
		time.Sleep(2 * serverConnectTimeout)
		if _, err := l.servers["healthy"].client.ListTools(t.Context()); err != nil {
			t.Fatalf("stream did not survive connection deadline: %v", err)
		}
	})
}

func TestLoaderCloseCancelsPendingHandshake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := NewLoader(LoaderConfig{AllowRemote: true, Egress: &testEgress{client: handshakeClient(t)}})
		l.declared["operator"] = ServerConfig{URL: "https://mcp.test/healthy"}
		done := make(chan error, 1)
		go func() { done <- l.AddServer(t.Context(), "slow", tools.MCPServerSpec{URL: "https://mcp.test/silent"}) }()
		synctest.Wait()
		if err := l.Close(); err != nil {
			t.Fatal(err)
		}
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("pending handshake after close: %v", err)
		}
		if err := l.AddServer(t.Context(), "late", tools.MCPServerSpec{URL: "https://mcp.test/healthy"}); err == nil {
			t.Error("closed loader started another server")
		}
		if len(l.ListServers()) != 0 {
			t.Error("closed loader published a pending server")
		}
	})
}
