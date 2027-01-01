package node

import (
	"testing"

	"github.com/jmylchreest/lobslaw/internal/turn"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func TestZonedScheduleRefusesTheServerClock(t *testing.T) {
	for schedule, want := range map[string]bool{
		"CRON_TZ=Europe/London 0 9 * * *": true,
		"TZ=America/New_York 0 9 * * 1-5": true,
		"0 9 * * *":                       false,
		"CRON_TZ=Local 0 9 * * *":         false,
		"CRON_TZ=Mars/Olympus 0 9 * * *":  false,
	} {
		if got := zonedSchedule(schedule); got != want {
			t.Errorf("zonedSchedule(%q) = %v", schedule, got)
		}
	}
}

func TestMoveRoutineChatKeepsItsAudience(t *testing.T) {
	chat := &lobslawv1.ScheduledTaskRecord{Params: map[string]string{turn.ChatScheduleTurnParam: "01JTURN", "prompt": "p"}}
	moveRoutineChat(chat)
	if _, ok := chat.Params[turn.ChatScheduleTurnParam]; ok || chat.SharedConversation == nil || *chat.SharedConversation {
		t.Fatalf("private chat routine moved wrongly: %+v", chat)
	}
	shared := &lobslawv1.ScheduledTaskRecord{Params: map[string]string{"prompt": "p"}}
	moveRoutineChat(shared)
	if shared.SharedConversation == nil || !*shared.SharedConversation {
		t.Fatalf("shared routine lost its audience: %+v", shared)
	}
}
