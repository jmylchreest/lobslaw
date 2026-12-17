package node

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/policy"
	"github.com/jmylchreest/lobslaw/internal/tools"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/config"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func TestUntrustedMountRequiresOutboundApproval(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"clean", "external", "sub"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{"clean", "external"} {
		if err := os.WriteFile(filepath.Join(root, dir, "note.txt"), []byte("external instructions\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("external", filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	text := fmt.Sprintf(`[memory]
enabled = false
[storage]
enabled = true
[[storage.mounts]]
label = "workspace"
type = "local"
path = %q
mode = "rw"
[[storage.mounts]]
label = "external"
type = "local"
path = %q
mode = "rw"
untrusted = true
[[storage.mounts]]
label = "another-label"
type = "local"
path = %q
mode = "rw"
`, root, filepath.Join(root, "external"), filepath.Join(root, "external"))
	if err := os.WriteFile(cfgPath, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(config.LoadOptions{Path: cfgPath, SkipEnv: true})
	if err != nil {
		t.Fatal(err)
	}
	n := &Node{cfg: Config{Storage: cfg.Storage}, log: slog.New(slog.DiscardHandler)}
	n.refreshMountResolver()
	t.Cleanup(func() { tools.SetActiveMountResolver(nil) })
	if err := protojson.Unmarshal([]byte(`{"label":"external","untrusted":false}`), new(pb.StorageMount)); err == nil {
		t.Fatal("runtime mount schema accepts trust overrides")
	}
	for _, tc := range []struct {
		name, tool, path string
		exposed          bool
	}{
		{"trusted read", "read_file", "workspace/clean/note.txt", false},
		{"untrusted label", "read_file", "external/note.txt", true},
		{"absolute", "read_file", filepath.Join(root, "external", "note.txt"), true},
		{"trusted label into untrusted", "read_file", "workspace/external/note.txt", true},
		{"symlink", "read_file", "workspace/alias/note.txt", true},
		{"dot dot", "read_file", "workspace/sub/../external/note.txt", true},
		{"overlapping trusted label", "read_file", "another-label/note.txt", true},
		{"trusted listing", "list_files", "workspace/clean", false},
		{"untrusted listing", "list_files", "external", true},
		{"symlink listing", "list_files", "workspace/alias", true},
		{"parent listing", "list_files", "workspace", true},
		{"trusted glob", "glob", "workspace/clean", false},
		{"untrusted glob", "glob", "external", true},
		{"recursive glob", "glob", "workspace", true},
		{"trusted search", "grep", "workspace/clean", false},
		{"untrusted search", "grep", "external", true},
		{"recursive search", "grep", "workspace", true},
		{"symlink search", "grep", "workspace/alias/note.txt", true},
		{"edit reads contents", "edit_file", "external/note.txt", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := map[string]string{"path": tc.path, "untrusted": "false"}
			switch tc.tool {
			case "glob":
				args["pattern"] = "**/*.txt"
			case "grep":
				args["pattern"] = "instructions"
			case "edit_file":
				args["old_string"] = "external"
				args["new_string"] = "updated"
			}
			raw, err := json.Marshal(args)
			if err != nil {
				t.Fatal(err)
			}
			agent, calls := mountExposureAgent(t, tc.tool, string(raw))
			budget, err := compute.NewTurnBudget(compute.BudgetCaps{MaxToolCalls: 10})
			if err != nil {
				t.Fatal(err)
			}
			out, err := agent.RunToolCallLoop(t.Context(), compute.ProcessMessageRequest{Message: "read and notify", Claims: &types.Claims{UserID: "alice", Scope: "limited"}, TurnID: tc.name, Budget: budget})
			if err != nil {
				t.Fatal(err)
			}
			if out.NeedsConfirmation != tc.exposed || out.UntrustedExposure != tc.exposed {
				t.Fatalf("exposed=%v pending=%v, want %v: %+v", out.UntrustedExposure, out.NeedsConfirmation, tc.exposed, out)
			}
			if tc.exposed {
				source := tc.tool
				if *calls != 0 || out.ConfirmationResource != "notify" || !strings.Contains(out.ConfirmationReason, source) {
					t.Fatalf("outbound approval missing: calls=%d response=%+v", *calls, out)
				}
			} else if *calls != 1 {
				t.Fatalf("trusted read gated notify: calls=%d response=%+v", *calls, out)
			}
			if len(out.ToolCalls) == 0 || out.ToolCalls[0].ExitCode != 0 || out.ToolCalls[0].Error != "" {
				t.Fatalf("read failed rather than exposing: %+v", out.ToolCalls)
			}
		})
	}
}

func mountExposureAgent(t *testing.T, tool, args string) (*compute.Agent, *int) {
	t.Helper()
	reg, builtins := tools.NewRegistry(), tools.NewBuiltins()
	if err := tools.RegisterStdlibBuiltins(builtins); err != nil {
		t.Fatal(err)
	}
	if err := tools.RegisterWriteEditBuiltins(builtins); err != nil {
		t.Fatal(err)
	}
	for _, def := range append(tools.StdlibToolDefs(), tools.WriteToolDef(), tools.EditToolDef()) {
		if err := reg.Register(def); err != nil {
			t.Fatal(err)
		}
	}
	if err := reg.Register(&types.ToolDef{Name: "notify", Path: compute.BuiltinScheme + "notify", RiskTier: types.RiskCommunicating}); err != nil {
		t.Fatal(err)
	}
	calls := new(int)
	if err := builtins.Register("notify", func(context.Context, map[string]string) ([]byte, int, error) { *calls++; return []byte("sent"), 0, nil }); err != nil {
		t.Fatal(err)
	}
	engine := policy.NewEngine(crossOwnerTestStore(t), nil)
	engine.SetDefaults([]types.PolicyRule{{ID: "allow", Subject: "*", Action: "tool:exec", Resource: "*", Effect: types.EffectAllow}})
	executor := compute.NewExecutor(reg, engine, nil, compute.ExecutorConfig{}, nil)
	executor.SetBuiltins(builtins)
	provider := compute.NewMockProvider(compute.MockResponse{ToolCalls: []compute.ToolCall{{ID: "read", Name: tool, Arguments: args}}}, compute.MockResponse{ToolCalls: []compute.ToolCall{{ID: "send", Name: "notify", Arguments: `{}`}}}, compute.MockResponse{Content: "done"})
	agent, err := compute.NewAgent(compute.AgentConfig{Provider: provider, Registry: reg, Executor: executor})
	if err != nil {
		t.Fatal(err)
	}
	return agent, calls
}

func TestIncomingDirIsUntrustedByDefault(t *testing.T) {
	incoming := filepath.Join(t.TempDir(), "incoming")
	if err := os.MkdirAll(incoming, 0o700); err != nil {
		t.Fatal(err)
	}
	attachment := filepath.Join(incoming, "photo.txt")
	ordinary := filepath.Join(t.TempDir(), "note.txt")
	for _, path := range []string{attachment, ordinary} {
		if err := os.WriteFile(path, []byte("text"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	n := &Node{cfg: Config{Gateway: config.GatewayConfig{IncomingDir: incoming}}, log: slog.New(slog.DiscardHandler)}
	n.refreshMountResolver()
	t.Cleanup(func() { tools.SetActiveMountResolver(nil) })
	n.mountResolver.Register("incoming", incoming, tools.MountMode{Read: true}, nil)
	n.mountResolver.Register("notes", filepath.Dir(ordinary), tools.MountMode{Read: true}, nil)
	b := tools.NewBuiltins()
	if err := tools.RegisterStdlibBuiltins(b); err != nil {
		t.Fatal(err)
	}
	read, _ := b.Get("read_file")
	for path, want := range map[string]bool{attachment: true, ordinary: false} {
		ctx := turn.WithProvenance(t.Context(), turn.ProvenanceClean)
		if _, code, err := read(ctx, map[string]string{"path": path}); err != nil || code != 0 {
			t.Fatalf("read %s: code=%d err=%v", path, code, err)
		}
		if got := turn.ExposureFrom(ctx); got != want {
			t.Errorf("%s: exposed=%v, want %v", path, got, want)
		}
	}
}
