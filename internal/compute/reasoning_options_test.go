package compute

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestOpenAIReasoningOptions(t *testing.T) {
	for _, tc := range []struct {
		name, effort string
		thinking     *bool
	}{
		{name: "default"},
		{name: "low", effort: "low"},
		{name: "high", effort: "high"},
		{name: "thinking disabled", thinking: new(false)},
		{name: "thinking enabled", thinking: new(true)},
		{name: "both", effort: "low", thinking: new(true)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]json.RawMessage
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				raw, ok := body["reasoning_effort"]
				if tc.effort == "" {
					if ok {
						t.Errorf("unexpected reasoning_effort %s", raw)
					}
				} else if string(raw) != `"`+tc.effort+`"` {
					t.Errorf("reasoning_effort = %s", raw)
				}
				raw, ok = body["chat_template_kwargs"]
				if tc.thinking == nil {
					if ok {
						t.Errorf("unexpected template kwargs %s", raw)
					}
				} else {
					var kwargs map[string]bool
					if err := json.Unmarshal(raw, &kwargs); err != nil {
						t.Error(err)
					}
					got, present := kwargs["enable_thinking"]
					if !present || got != *tc.thinking {
						t.Errorf("template kwargs = %s", raw)
					}
				}
				_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"OK"}}]}`))
			}))
			defer srv.Close()
			client, err := OpenAIChatFactory(ChatDriverConfig{Endpoint: srv.URL, Model: "local", HTTPClient: srv.Client(), ReasoningEffort: tc.effort, EnableThinking: tc.thinking})
			if err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if _, err := client.Chat(context.Background(), ChatRequest{Messages: []Message{{Role: "user", Content: "Hello"}}}); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
