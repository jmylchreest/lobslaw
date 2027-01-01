package gateway

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/jmylchreest/lobslaw/internal/logging"
	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// ownerOperation is what an owner's page gets for a command.
func ownerOperation(command string) *pb.TaskOperation {
	shown, hidden := turn.OwnerText(command)
	return &pb.TaskOperation{Action: "shell:exec", Summary: shown, Resource: shown, HasHiddenParts: hidden}
}

func TestSharedTaskTextMatchesLogs(t *testing.T) {
	t.Parallel()
	key := "-----BEGIN PRIVATE " + "KEY-----\n" + strings.Repeat("Ab3+", 16) + "\nAb3=\n-----END PRIVATE " + "KEY-----"
	for _, tc := range []struct {
		name, command string
		hidden        bool
	}{
		{"nothing hidden", "list files | sort", false},
		{"value", "TOKEN=Made-up1; list files", true},
		{"quoted words", `TOKEN="Made-up1 two three"; list files`, true},
		{"value with signs", "TOKEN=Made{up}$1 list files", true},
		{"bearer value", "authorization=Bearer Made-up1 list files", true},
		{"header with signs", `get -H "Authorization: Bearer Made$up1" x`, true},
		{"key", "save '" + key + "'", true},
		{"named key", `private_key="` + key + `"`, true},
		{"sign-in in a link", "get https://" + "ann:Made-up1" + "@example.test/a", true},
		{"value in a link", "get https://example.test/a?token=Made-up1&b=2", true},
		{"spaced card number", "pay 4111 1111 1111 1111", true},
		{"user ID", "Remove user_id=ann", true},
		{"page ID", "Remove page 0198c5de-aaaa-7bbb-8ccc-0123456789ab", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			summary, resource, hidden := sharedTaskText(ownerOperation(tc.command))
			if want := logging.SanitizeText(tc.command); summary != want || resource != want {
				t.Errorf("got %q and %q, want %q as in logs", summary, resource, want)
			}
			if hidden != tc.hidden {
				t.Errorf("hidden parts reported %v", hidden)
			}
		})
	}
}

func TestTaskMessagesSayWhenPartIsHidden(t *testing.T) {
	t.Parallel()
	hiddenParameter := ownerOperation("list files")
	hiddenParameter.HasHiddenParts = true
	for _, tc := range []struct {
		name string
		op   *pb.TaskOperation
		note bool
	}{
		{"nothing hidden", ownerOperation("list files"), false},
		{"hidden from the owner", ownerOperation("TOKEN=Made-up1; list files"), true},
		{"hidden only here", ownerOperation("Remove user_id=Made-up1"), true},
		{"hidden parameter", hiddenParameter, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			check := func(where, text string) {
				if strings.Contains(text, hiddenTaskNote) != tc.note || strings.Contains(text, "Made-up1") {
					t.Errorf("%s: %q", where, text)
				}
			}
			synctest.Test(t, func(t *testing.T) {
				h, fake, messages := taskTelegram(t)
				fake.task.Operation = tc.op
				if _, err := h.listTasks(t.Context(), 1, "alice", ""); err != nil {
					t.Fatal(err)
				}
				// Short details share the message with the buttons.
				for i, m := range *messages {
					check(fmt.Sprintf("Telegram %d", i), m.Text)
				}
			})
			w := httptest.NewRecorder()
			new(WebhookHandler).writeTask(w, &pb.TaskApprovalRecord{State: pb.TaskApprovalState_TASK_APPROVAL_STATE_WAITING, Operation: tc.op})
			var out struct {
				Reply  string `json:"reply"`
				Reason string `json:"confirmation_reason"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
			check("webhook reply", out.Reply)
			check("webhook reason", out.Reason)
		})
	}
}
