package turn

import (
	"testing"

	"google.golang.org/protobuf/proto"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestServiceInboxRequiresRestrictedAuthority(t *testing.T) {
	t.Parallel()
	valid := &pb.BotInboxItem{Recipient: "worker", Sender: "service:ci", RequestedBy: "service:ci", TaskClaims: &pb.Claims{UserId: "bot:worker"}, SharedConversation: new(true), UntrustedExposure: true, ExposureClassified: true}
	if !IsServiceInbox(valid) {
		t.Fatal("restricted service item refused")
	}
	for _, tc := range []struct {
		name   string
		change func(*pb.BotInboxItem)
	}{
		{name: "owner requester", change: func(item *pb.BotInboxItem) { item.RequestedBy = "user:alice" }},
		{name: "empty name", change: func(item *pb.BotInboxItem) { item.Sender, item.RequestedBy = "service:", "service:" }},
		{name: "owner claims", change: func(item *pb.BotInboxItem) { item.TaskClaims.UserId = "alice" }},
		{name: "roles", change: func(item *pb.BotInboxItem) { item.TaskClaims.Roles = []string{"operator"} }},
		{name: "scope", change: func(item *pb.BotInboxItem) { item.TaskClaims.Scope = "owner" }},
		{name: "private", change: func(item *pb.BotInboxItem) { item.SharedConversation = new(false) }},
		{name: "missing audience", change: func(item *pb.BotInboxItem) { item.SharedConversation = nil }},
		{name: "not exposed", change: func(item *pb.BotInboxItem) { item.UntrustedExposure = false }},
		{name: "unclassified", change: func(item *pb.BotInboxItem) { item.ExposureClassified = false }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			item := proto.Clone(valid).(*pb.BotInboxItem)
			tc.change(item)
			if IsServiceInbox(item) {
				t.Fatal("unsafe service authority accepted")
			}
		})
	}
	if IsServiceInbox(nil) {
		t.Fatal("missing item accepted")
	}
}
