package app_test

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"uuid"

	"github.com/vaayne/dex/internal/api"
)

func TestUserTunesAnIsolatedEventSession(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDex(t, dir, "")
	d.setModel(t, "tool-names")
	ctx := t.Context()
	conn := controlWriteDB(t, dir)
	subscription := uuid.NewV7().String()

	// Given an enabled subscription with a dedicated Event Session.
	if _, err := conn.ExecContext(ctx, `INSERT INTO plugins(name, enabled) VALUES ('fixture', 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO event_subscriptions(id, plugin_name, name, enabled, config, bot_id)
		VALUES (?, 'fixture', 'Feed', 1, '{}', 'default')`, subscription); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO sessions(id, bot_id, channel_key, title, created_at)
		VALUES ((SELECT last_id + 1 FROM session_id_watermark WHERE id = 1), 'default', ?, 'Feed', 1)`, "event:"+subscription); err != nil {
		t.Fatal(err)
	}

	// When the Owner opens it and sends a tuning message through the normal API.
	subscriptionPath := "/api/settings/events/" + subscription
	var view api.EventSubscriptionSession
	d.must(t, http.MethodGet, subscriptionPath+"/session", nil, &view)
	checkSession := func(readOnly bool) {
		t.Helper()
		var detail api.Session
		d.must(t, http.MethodGet, fmt.Sprintf("/api/bots/default/sessions/%d", view.SessionId), nil, &detail)
		if detail.SubscriptionId == nil || *detail.SubscriptionId != subscription || detail.ReadOnly == nil || *detail.ReadOnly != readOnly {
			t.Fatalf("want subscription %s and readOnly=%t, got %+v", subscription, readOnly, detail)
		}
	}
	checkSession(false)
	id := d.send(t, view.SessionId, "Show tools for this tuning turn")

	// Then the model sees the Event tools and the Session stays out of the switcher.
	eventually(t, "the Event tuning turn settles", func() (bool, any) {
		var status, answer string
		err := conn.QueryRowContext(ctx, `SELECT status, coalesce(answer, '') FROM submissions WHERE id = ?`, id).Scan(&status, &answer)
		names := strings.Split(answer, ",")
		return err == nil && status == "done" && slices.Contains(names, "event_read") && slices.Contains(names, "event_report") &&
				!slices.Contains(names, "bash") && !slices.Contains(names, "codemode") && !slices.Contains(names, "session_new") &&
				!slices.ContainsFunc(names, func(name string) bool { return strings.HasPrefix(name, "prompt_") }),
			fmt.Sprintf("status=%s tools=%q error=%v", status, answer, err)
	})
	d.setModel(t, "direct")
	if got := taskTurn(t, d, view.SessionId, "prompt_list {}"); !strings.Contains(got, "Tool prompt_list is not available") {
		t.Fatalf("Event Prompt call = %q", got)
	}
	for _, item := range d.sessions(t) {
		if item.ID == view.SessionId {
			t.Fatal("Event Session appeared in the switcher")
		}
	}
	if _, err := conn.ExecContext(ctx, `DELETE FROM event_subscriptions WHERE id = ?`, subscription); err != nil {
		t.Fatal(err)
	}
	d.must(t, http.MethodGet, subscriptionPath+"/session", nil, &view)
	checkSession(true)
	if !view.ReadOnly {
		t.Fatal("deleted subscription history did not become read-only")
	}
	d.must(t, http.MethodPost, sessionPath(view.SessionId, "messages"),
		map[string]string{"id": uuid.NewV7().String(), "text": "Try to change deleted history"}, nil, http.StatusBadRequest)

}
