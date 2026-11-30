package app_test

import (
	"net/http"
	"testing"
)

func TestUserSetsGlobalQuietHours(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	const settingsPath = "/api/settings"
	const quietHoursPath = settingsPath + "/quiet-hours"
	type quietHours struct {
		Start    string `json:"start"`
		End      string `json:"end"`
		Timezone string `json:"timezone"`
	}
	check := func(want quietHours) {
		t.Helper()
		var view struct {
			QuietHours *quietHours `json:"quietHours"`
		}
		d.must(t, http.MethodGet, settingsPath, nil, &view)
		if view.QuietHours == nil || *view.QuietHours != want {
			t.Fatalf("quietHours = %+v, want %+v", view.QuietHours, want)
		}
	}

	// Given Quiet Hours are off by default.
	check(quietHours{})
	// When the user saves a schedule, Settings returns it.
	cfg := quietHours{"23:00", "08:00", "America/New_York"}
	var saved quietHours
	d.must(t, http.MethodPut, quietHoursPath, cfg, &saved)
	if saved != cfg {
		t.Fatalf("saved = %+v, want %+v", saved, cfg)
	}
	check(cfg)
	// Then an invalid update cannot replace the saved schedule.
	d.must(t, http.MethodPut, quietHoursPath, quietHours{"23:00", "23:00", "UTC"}, nil, http.StatusBadRequest)
	check(cfg)
	d.must(t, http.MethodPut, quietHoursPath, quietHours{}, nil)
	check(quietHours{})
}
