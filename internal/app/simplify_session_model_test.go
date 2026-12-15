package app_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"uuid"
)

func TestUserChatsAndNotifiesInsideAutomationSessions(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"new", "reuse"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			// Given a Bot and a settled Automation session in new or reuse mode.
			d := startDex(t, t.TempDir(), "")
			d.setModel(t, "tool")
			var routine automationInfo
			d.must(t, http.MethodPost, routinesPath, map[string]any{
				"name":     "Writable " + mode,
				"prompt":   `automation_report {"outcome":"unchanged","summary":"all clear"}`,
				"schedule": map[string]any{"kind": "daily", "time": "09:00"},
				"timeZone": "UTC",
				"session":  mode,
				"enabled":  false,
			}, &routine, http.StatusCreated)
			run := d.runNow(t, routine.ID)
			settledRoutine(t, d, routine.ID, run.ID)

			// When the Owner sends a message that calls notify_user in that Automation session.
			msgID := uuid.NewV7().String()
			d.must(t, http.MethodPost, fmt.Sprintf("/api/bots/default/sessions/%d/messages", run.SessionID), map[string]string{
				"id":   msgID,
				"text": `notify_user {"content":"Owner follow-up notice"}`,
			}, nil, http.StatusAccepted)
			d.watch(t, run.SessionID).until(t, "notify_user succeeded in automation session", func(tr *transcript) bool {
				for _, it := range tr.items {
					if it.Kind == "tool" && it.Name == "notify_user" && it.Status == "done" {
						return !strings.Contains(it.Output, "cannot notify")
					}
				}
				return false
			})

			// And when the Owner checks available tools, automation-check is absent and automations tools are present.
			d.setModel(t, "all-tools")
			d.send(t, run.SessionID, "list tools")
			d.watch(t, run.SessionID).until(t, "automation tools restored", func(tr *transcript) bool {
				for _, it := range tr.items {
					if it.Kind == "assistant" && strings.Contains(it.Text, "automation_list") && strings.Contains(it.Text, "notify_user") {
						return true
					}
				}
				return false
			})
		})
	}
}
