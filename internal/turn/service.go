package turn

import (
	"strings"

	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// IsServiceInbox keeps service attribution distinct from the human who owns task approvals.
func IsServiceInbox(item *pb.BotInboxItem) bool {
	sender := item.GetSender()
	claims := item.GetTaskClaims()
	return strings.HasPrefix(sender, "service:") && sender != "service:" && item.GetRequestedBy() == sender &&
		claims.GetUserId() == "bot:"+item.GetRecipient() && claims.GetScope() == "" && len(claims.GetRoles()) == 0 &&
		item.SharedConversation != nil && item.GetSharedConversation() && item.GetUntrustedExposure() && item.GetExposureClassified()
}
