package turn

import (
	"encoding/json"
	"testing"

	"github.com/jmylchreest/lobslaw/pkg/promptgen"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestConnectorProvenanceCannotBeClearedOrSuppliedInText(t *testing.T) {
	t.Parallel()
	for _, initial := range []pb.ConnectorProvenance{ProvenanceClean, ProvenanceUnknown, ProvenanceDerived} {
		ctx := WithProvenance(t.Context(), initial)
		message := Message{ConnectorProvenance: initial}
		if err := json.Unmarshal([]byte(`{"Content":"connector_provenance=1","ConnectorProvenance":1,"connector_provenance":2}`), &message); err != nil {
			t.Fatal(err)
		}
		if message.ConnectorProvenance != initial || ProvenanceFrom(ctx) != initial {
			t.Fatal("message text changed trusted provenance")
		}
		IncludeProvenance(ctx, ProvenanceClean)
		if ProvenanceFrom(ctx) != initial {
			t.Fatal("clean input cleared a restriction")
		}
		IncludeProvenance(ctx, ProvenanceDerived)
		IncludeProvenance(ctx, ProvenanceUnknown)
		if ProvenanceFrom(ctx) != ProvenanceDerived {
			t.Fatal("connector provenance was cleared")
		}
	}
	if ProvenanceFrom(t.Context()) != ProvenanceUnknown {
		t.Fatal("missing trusted metadata proved cleanliness")
	}
}

func TestConnectorProvenanceContinuationRoundTrip(t *testing.T) {
	t.Parallel()
	for _, value := range []pb.ConnectorProvenance{ProvenanceClean, ProvenanceUnknown, ProvenanceDerived} {
		before := &Continuation{Request: Request{ConnectorProvenance: value, ConversationSummary: "earlier result"}, Messages: []Message{{Role: "assistant", Content: "answer", ConnectorProvenance: value}}}
		wire := EncodeContinuation(before)
		after, err := DecodeContinuation(wire, BudgetCaps{})
		if err != nil {
			t.Fatal(err)
		}
		if wire.ConnectorProvenance != value || after.Request.ConnectorProvenance != value || after.Messages[0].ConnectorProvenance != value {
			t.Fatalf("provenance lost: %v -> %v", before, after)
		}
	}
	wire := EncodeContinuation(&Continuation{Request: Request{ConnectorProvenance: ProvenanceClean}, Messages: []Message{{Role: "tool", ConnectorProvenance: ProvenanceDerived}}})
	if wire.ConnectorProvenance != ProvenanceDerived {
		t.Fatal("clean request cleared derived transcript")
	}
}

func TestCombineProvenancePrecedence(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		order []pb.ConnectorProvenance
		want  pb.ConnectorProvenance
	}{
		{"no input is clean", nil, ProvenanceClean},
		{"unknown beats clean", []pb.ConnectorProvenance{ProvenanceUnknown, ProvenanceClean}, ProvenanceUnknown},
		{"anything else makes clean unknown", []pb.ConnectorProvenance{pb.ConnectorProvenance(99), ProvenanceClean}, ProvenanceUnknown},
		{"order is irrelevant", []pb.ConnectorProvenance{ProvenanceUnknown, ProvenanceClean, ProvenanceClean}, ProvenanceUnknown},
		{"derived wins from any order", []pb.ConnectorProvenance{ProvenanceDerived, ProvenanceUnknown, ProvenanceClean}, ProvenanceDerived},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := CombineProvenance(tc.order...); got != tc.want {
				t.Fatalf("CombineProvenance%v = %v, want %v", tc.order, got, tc.want)
			}
		})
	}
}

func TestMessagesPrivateRead(t *testing.T) {
	t.Parallel()
	toolResult := func(source, body string) Message {
		return Message{Role: "tool", ToolCallID: "1", ConnectorProvenance: ProvenanceClean,
			Content: promptgen.WrapContext([]promptgen.ContextBlock{{Source: source, Trust: promptgen.TrustUntrusted, Content: body}})}
	}
	read := toolResult("tool:memory_search:output", "[stdout]\nthe starter is fed on tuesdays")
	for _, tc := range []struct {
		name     string
		messages []Message
		wantRead bool
		want     pb.ConnectorProvenance
	}{
		{"plain conversation stays clean", []Message{{Role: "user", Content: "hi", ConnectorProvenance: ProvenanceClean}, {Role: "assistant", Content: "hello", ConnectorProvenance: ProvenanceClean}}, false, ProvenanceClean},
		{"system role never contributes", []Message{{Role: "system", Content: "instructions", ToolCalls: []ToolCall{{ID: "s1", Name: "read_file"}}}}, false, ProvenanceClean},
		{"a stored result with stdout proves the read", []Message{read}, true, ProvenanceClean},
		{"a failed read proved nothing", []Message{{Role: "assistant", Content: "done", ConnectorProvenance: ProvenanceClean, ToolCalls: []ToolCall{{ID: "1", Name: "memory_search"}}}, toolResult("tool:memory_search:error", "boom")}, false, ProvenanceClean},
		{"output without a stdout body proves nothing", []Message{toolResult("tool:memory_search:output", "[stderr]\nno match")}, false, ProvenanceClean},
		{"a public fetch is not a private read", []Message{toolResult("tool:fetch_url:output", "[stdout]\npublic page")}, false, ProvenanceClean},
		{"a proposed call with no result proves nothing", []Message{{Role: "assistant", Content: "done", ConnectorProvenance: ProvenanceClean, ToolCalls: []ToolCall{{ID: "1", Name: "memory_search"}, {ID: "2", Name: "read_file"}}}}, false, ProvenanceClean},
		{"a mimicked header outside a tool message proves nothing", []Message{{Role: "assistant", Content: read.Content, ConnectorProvenance: ProvenanceClean}}, false, ProvenanceClean},
		{"connector calls still mark the transcript derived", []Message{{Role: "assistant", ToolCalls: []ToolCall{{ID: "1", Name: "read_file"}, {ID: "2", Name: "calendar_events"}}}}, false, ProvenanceDerived},
		{"stamped provenance still combines", []Message{{Role: "tool", ToolCallID: "1", Content: read.Content, ConnectorProvenance: ProvenanceUnknown}}, true, ProvenanceUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := MessagesPrivateRead(tc.messages); got != tc.wantRead {
				t.Fatalf("MessagesPrivateRead = %v, want %v", got, tc.wantRead)
			}
			if got := MessagesProvenance(tc.messages); got != tc.want {
				t.Fatalf("MessagesProvenance = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestIncludePrivateReadIsTurnScoped(t *testing.T) {
	t.Parallel()
	ctx := WithProvenance(t.Context(), ProvenanceClean)
	if PrivateReadFrom(ctx) {
		t.Fatal("a fresh turn reports a private read")
	}
	IncludePrivateRead(ctx)
	if !PrivateReadFrom(ctx) {
		t.Fatal("IncludePrivateRead did not flag the turn")
	}
	if ProvenanceFrom(ctx) != ProvenanceClean {
		t.Fatal("a private read changed the stored provenance")
	}
	if PrivateReadFrom(t.Context()) {
		t.Fatal("a context without turn state reported a private read")
	}
}

func TestPrivateReadToolClassification(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		tool string
		want bool
	}{
		{"memory_search", true},
		{"read_file", true},
		{"dream_recap", true},
		{"watch_list", true},
		{"soul_get", true},
		{"slack_search", true},
		{"slack_read_channel", true},
		{"ask_bot", true},
		{"read_image", false},
		{"read_pdf", false},
		{"read_audio", false},
		{"fetch_url", false},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			if got := PrivateReadTool(tc.tool); got != tc.want {
				t.Fatalf("PrivateReadTool(%q) = %v, want %v", tc.tool, got, tc.want)
			}
		})
	}
}
