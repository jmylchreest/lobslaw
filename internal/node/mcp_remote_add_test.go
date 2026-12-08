package node

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/egress"
	"github.com/jmylchreest/lobslaw/internal/mcp"
	"github.com/jmylchreest/lobslaw/internal/tools"
	"github.com/jmylchreest/lobslaw/pkg/config"
)

// configuredRemoteHost is a declared server whose dial is refused at once, so tests stay offline.
const configuredRemoteHost = "127.0.0.1"

// directEgress dials without a proxy; explicit because other tests here swap the global provider.
type directEgress struct{ client *http.Client }

func (p directEgress) For(role string) egress.Client {
	return directClient{role: role, client: p.client}
}

type directClient struct {
	role   string
	client *http.Client
}

func (c directClient) HTTPClient() *http.Client { return c.client }
func (c directClient) Role() string             { return c.role }
func (directClient) DialContext(ctx context.Context, addr string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
}

func newMCPRuntime(t *testing.T, allowRemote bool) mcpRuntime {
	t.Helper()
	return newMCPRuntimeWith(t, allowRemote, &http.Client{})
}

// newMCPRuntimeWith declares one remote server that cannot start, so nothing is running at boot.
func newMCPRuntimeWith(t *testing.T, allowRemote bool, client *http.Client) mcpRuntime {
	t.Helper()
	n := nodeWithMCP(nil)
	n.mcpLoader = mcp.NewLoader(mcp.LoaderConfig{AllowRemote: allowRemote, Logger: n.log, Egress: directEgress{client: client}})
	t.Cleanup(func() { _ = n.mcpLoader.Close() })
	if err := n.mcpLoader.StartDirect(t.Context(), map[string]mcp.ServerConfig{
		"kitchen": {URL: "https://" + configuredRemoteHost + ":1/sse"},
	}); err != nil {
		t.Fatal(err)
	}
	return mcpRuntime{Loader: n.mcpLoader, n: n}
}

func TestRemoteMCPAddAsksNamingTheHost(t *testing.T) {
	t.Parallel()
	gate := tools.MCPAddGate(newMCPRuntime(t, true))
	args := map[string]string{"name": "pantry", "url": "https://" + configuredRemoteHost + ":1/pantry"}

	err := gate(t.Context(), nil, args)
	req, ok := errors.AsType[*compute.ConfirmationRequest](err)
	if !ok || !errors.Is(err, compute.ErrRequireConfirm) {
		t.Fatalf("err = %v; want a confirmation", err)
	}
	if req.Action != tools.MCPRemoteAddAction || req.Grantable {
		t.Errorf("action %q grantable %v; want %q, exact-operation only", req.Action, req.Grantable, tools.MCPRemoteAddAction)
	}
	if !strings.Contains(req.Summary, configuredRemoteHost+":1") || !strings.Contains(req.Summary, "pantry") {
		t.Errorf("summary %q does not name the server and the host:port dialled", req.Summary)
	}
	if err := gate(compute.WithTurnApproval(t.Context(), req.Action, req.Resource), nil, args); err != nil {
		t.Errorf("approved addition still gated: %v", err)
	}
	if err := gate(t.Context(), nil, map[string]string{"name": "fs", "command": "mcp-fs"}); !errors.Is(err, compute.ErrRequireConfirm) {
		t.Errorf("stdio addition requires confirmation: %v", err)
	}

	// An addition that would fail anyway is refused before anyone is asked.
	for _, name := range []string{"", "pan.try", "kitchen"} {
		err := gate(t.Context(), nil, map[string]string{"name": name, "url": args["url"]})
		if _, asked := errors.AsType[*compute.ConfirmationRequest](err); asked || err == nil {
			t.Errorf("name %q: err = %v; want a refusal without a prompt", name, err)
		}
	}
}

// Deleting the gate's registration must fail a test: without it a remote add asks nobody.
func TestMCPAddConfirmationIsWiredIntoTheExecutor(t *testing.T) {
	t.Parallel()
	n := newMCPRuntime(t, true).n
	n.cfg.MCP.AllowRemote = true
	n.toolRegistry = tools.NewRegistry()
	n.builtinsRegistry = tools.NewBuiltins()
	n.executor = compute.NewExecutor(n.toolRegistry, nil, nil, compute.ExecutorConfig{}, n.log)
	n.registerMCPToolsWithCompute()

	err := n.executor.CheckGate(t.Context(), nil, tools.MCPAddTool,
		map[string]string{"name": "pantry", "url": "https://" + configuredRemoteHost + ":1/pantry"})
	if _, asked := errors.AsType[*compute.ConfirmationRequest](err); !asked {
		t.Fatalf("CheckGate err = %v; want the remote-add confirmation", err)
	}
}

func TestRemoteMCPAddRefusesHostOutsideAllowlist(t *testing.T) {
	t.Parallel()
	rt := newMCPRuntime(t, true)
	gate := tools.MCPAddGate(rt)
	args := map[string]string{"name": "pantry", "url": "https://evil.example.org/sse"}

	// An approval for this exact operation still cannot widen the operator's hosts.
	approved := compute.WithTurnApproval(t.Context(), tools.MCPRemoteAddAction, args["name"]+" "+args["url"])
	for _, ctx := range []context.Context{t.Context(), approved} {
		err := gate(ctx, nil, args)
		if _, asked := errors.AsType[*compute.ConfirmationRequest](err); asked || !errors.Is(err, config.ErrMCPHostNotAllowed) {
			t.Fatalf("err = %v; want a refusal without a prompt", err)
		}
	}
	if err := rt.AddServer(t.Context(), "pantry", tools.MCPServerSpec{URL: args["url"]}); !errors.Is(err, config.ErrMCPHostNotAllowed) {
		t.Fatalf("AddServer err = %v; want ErrMCPHostNotAllowed", err)
	}
	if _, pinned := mcpEgressHosts(rt.n)["pantry"]; pinned {
		t.Error("a refused addition was given an egress role")
	}
}

// The hidden parameter is also refused if the model sends it anyway.
func TestRemoteMCPAddIsRefusedWhileRemoteIsOff(t *testing.T) {
	t.Parallel()
	rt := newMCPRuntime(t, false)
	args := map[string]string{"name": "pantry", "url": "https://" + configuredRemoteHost + ":1/pantry"}
	if err := tools.MCPAddGate(rt)(t.Context(), nil, args); !errors.Is(err, config.ErrMCPRemoteDisabled) {
		t.Fatalf("gate err = %v; want ErrMCPRemoteDisabled", err)
	}
	if err := rt.AddServer(t.Context(), "pantry", tools.MCPServerSpec{URL: args["url"]}); !errors.Is(err, config.ErrMCPRemoteDisabled) {
		t.Fatalf("AddServer err = %v; want ErrMCPRemoteDisabled", err)
	}
}

// The role must exist while the dial is in flight: the proxy denies an unknown role.
func TestRuntimeRemoteAdditionIsPinnedToItsHost(t *testing.T) {
	t.Parallel()
	rt := newMCPRuntime(t, true)
	ln, err := net.Listen("tcp", configuredRemoteHost+":0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	atDial := make(chan []string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		atDial <- mcpEgressHosts(rt.n)["pantry"]
		_ = conn.Close()
	}()

	if err := rt.AddServer(t.Context(), "pantry", tools.MCPServerSpec{URL: "https://" + ln.Addr().String() + "/pantry"}); err == nil {
		t.Fatal("a dial the server hung up on succeeded")
	}
	select {
	case hosts := <-atDial:
		if len(hosts) != 1 || hosts[0] != configuredRemoteHost {
			t.Errorf("role at dial time = %v; want only %s", hosts, configuredRemoteHost)
		}
	default:
		t.Fatal("the addition never dialled")
	}
	if _, pinned := mcpEgressHosts(rt.n)["pantry"]; pinned {
		t.Error("a failed addition kept its egress role")
	}
}

// A taken name is refused before it is pinned, and a failed remove keeps the role it had.
func TestRuntimeRemotePinFollowsTheLoader(t *testing.T) {
	t.Parallel()
	rt := newMCPRuntime(t, true)
	// Observed at each regeneration: the pin is undone afterwards, so only this sees a leak.
	var refreshes []map[string][]string
	rt.n.onMCPEgressRefresh = func() { refreshes = append(refreshes, mcpEgressHosts(rt.n)) }

	if err := rt.AddServer(t.Context(), "kitchen", tools.MCPServerSpec{URL: "https://" + configuredRemoteHost + ":1/x"}); err == nil {
		t.Fatal("a declared name was accepted")
	}
	if err := rt.AddServer(t.Context(), "pantry", tools.MCPServerSpec{URL: "https://" + configuredRemoteHost + ":1/x"}); err == nil {
		t.Fatal("dial to a closed port succeeded")
	}
	if len(refreshes) == 0 {
		t.Fatal("no refresh observed; the check below would prove nothing")
	}
	for i, hosts := range refreshes {
		if _, leaked := hosts["kitchen"]; leaked {
			t.Errorf("refresh %d gave the declared name kitchen a runtime role: %v", i, hosts["kitchen"])
		}
	}

	rt.n.mcpRemotes.pin("ghost", configuredRemoteHost)
	if err := rt.RemoveServer(t.Context(), "ghost"); err == nil {
		t.Fatal("removing an unknown server succeeded")
	}
	if _, pinned := mcpEgressHosts(rt.n)["ghost"]; !pinned {
		t.Error("a failed remove dropped the role")
	}
}
