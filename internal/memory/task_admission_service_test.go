package memory

import (
	"testing"

	bolt "go.etcd.io/bbolt"
	"google.golang.org/protobuf/proto"

	"github.com/jmylchreest/lobslaw/internal/turn"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func restrictedServiceItem() *pb.BotInboxItem {
	return &pb.BotInboxItem{Recipient: "worker", Sender: "service:ci", RequestedBy: "service:ci", Kind: pb.InboxKind_INBOX_KIND_TASK, Body: "Review the report", TaskClaims: &pb.Claims{UserId: "bot:worker"}, SharedConversation: new(true), UntrustedExposure: true, ExposureClassified: true}
}

func TestServiceInboxRequiresExposureContract(t *testing.T) {
	t.Parallel()
	raft, fsm := newTestRaft(t)
	inbox := NewInboxService(raft, fsm.store, 0)
	if _, err := inbox.Post(t.Context(), restrictedServiceItem()); err == nil {
		t.Fatal("service exposure could be silently stripped")
	}
	if err := fsm.store.loadDB().Update(func(tx *bolt.Tx) error { return activateContract(tx, contractUntrustedExposure, fsm.store.cipher) }); err != nil {
		t.Fatal(err)
	}
	item, err := inbox.Post(t.Context(), restrictedServiceItem())
	if err != nil || !turn.IsServiceInbox(item) {
		t.Fatalf("service post: %v %v", item, err)
	}
	stored, err := inbox.Get(t.Context(), "worker", item.Id)
	if err != nil || !turn.IsServiceInbox(stored) {
		t.Fatalf("stored service: %v %v", stored, err)
	}
}

func TestServiceInboxAdmissionPreservesRequester(t *testing.T) {
	for _, service := range []bool{true, false} {
		name := "service"
		if !service {
			name = "operator"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			raft, fsm := newTestRaft(t)
			if err := fsm.store.loadDB().Update(func(tx *bolt.Tx) error { return activateContract(tx, contractUntrustedExposure, fsm.store.cipher) }); err != nil {
				t.Fatal(err)
			}
			if _, err := NewBotService(raft, fsm.store).Put(t.Context(), &pb.BotRecord{Id: "worker", Enabled: true, Owner: "user:alice"}, 0); err != nil {
				t.Fatal(err)
			}
			inbox := NewInboxService(raft, fsm.store, 0)
			input := restrictedServiceItem()
			want := "service:ci"
			if !service {
				input.Sender, input.RequestedBy = "operator", "user:alice"
				input.TaskClaims = &pb.Claims{UserId: "alice", Roles: []string{"operator"}}
				want = "user:alice"
			}
			if _, err := inbox.Post(t.Context(), input); err != nil {
				t.Fatal(err)
			}
			claimed, err := inbox.Claim(t.Context(), "worker", "node")
			if err != nil || claimed == nil {
				t.Fatalf("claim: %v %v", claimed, err)
			}
			tasks, err := NewTaskApprovalStore(raft, fsm.store)
			if err != nil {
				t.Fatal(err)
			}
			out, err := tasks.CreateTaskApproval(t.Context(), &pb.CreateTaskApprovalRequest{Owner: "user:alice", Actor: "bot:worker", Inbox: claimed})
			if err != nil {
				t.Fatal(err)
			}
			stored, err := inbox.Get(t.Context(), "worker", claimed.Id)
			if err != nil || stored.RequestedBy != want || stored.Sender != input.Sender || out.Record.Owner != "user:alice" {
				t.Fatalf("admission changed requester: %v %v", stored, err)
			}
		})
	}
}

func TestServiceInboxCannotChangeRequesterAtAdmission(t *testing.T) {
	t.Parallel()
	raft, fsm := newTestRaft(t)
	if err := fsm.store.loadDB().Update(func(tx *bolt.Tx) error { return activateContract(tx, contractUntrustedExposure, fsm.store.cipher) }); err != nil {
		t.Fatal(err)
	}
	if _, err := NewBotService(raft, fsm.store).Put(t.Context(), &pb.BotRecord{Id: "worker", Enabled: true, Owner: "user:alice"}, 0); err != nil {
		t.Fatal(err)
	}
	inbox := NewInboxService(raft, fsm.store, 0)
	if _, err := inbox.Post(t.Context(), restrictedServiceItem()); err != nil {
		t.Fatal(err)
	}
	claimed, err := inbox.Claim(t.Context(), "worker", "node")
	if err != nil || claimed == nil {
		t.Fatalf("claim: %v %v", claimed, err)
	}
	tasks, err := NewTaskApprovalStore(raft, fsm.store)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		change func(*pb.BotInboxItem)
	}{
		{name: "different service", change: func(item *pb.BotInboxItem) { item.Sender, item.RequestedBy = "service:other", "service:other" }},
		{name: "owner requester", change: func(item *pb.BotInboxItem) { item.RequestedBy = "user:alice" }},
		{name: "owner role", change: func(item *pb.BotInboxItem) { item.TaskClaims.Roles = []string{"operator"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := proto.Clone(claimed).(*pb.BotInboxItem)
			tc.change(changed)
			if _, err := tasks.CreateTaskApproval(t.Context(), &pb.CreateTaskApprovalRequest{Owner: "user:alice", Actor: "bot:worker", Inbox: changed}); err == nil {
				t.Fatal("admission changed service identity")
			}
		})
	}
}
