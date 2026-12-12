package app_test

import (
	"fmt"
	"net/http"
	"testing"
	"uuid"
)

func TestUserSeesWhenEachComposerCanChangeRunners(t *testing.T) {
	t.Parallel()
	// Given a new Main and a new isolated session with no inputs.
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "echo")
	const base = "/api/bots/default/sessions"
	type options struct {
		ID             int64  `json:"id"`
		RunnerEditable bool   `json:"runnerEditable"`
		Cwd            string `json:"cwd"`
	}
	var main, other options
	d.must(t, http.MethodGet, base+"/main", nil, &main, http.StatusOK)
	d.must(t, http.MethodPost, base, nil, &other, http.StatusCreated)
	for _, initial := range []options{main, other} {
		path := fmt.Sprintf("%s/%d", base, initial.ID)
		if !initial.RunnerEditable {
			t.Fatalf("new session %d must permit Runner selection", initial.ID)
		}
		cwd := t.TempDir()
		d.must(t, http.MethodPut, path+"/project", map[string]string{"cwd": cwd}, nil, http.StatusOK)
		// When the owner sends a message, the editable capability follows the persisted input.
		d.must(t, http.MethodPost, path+"/messages", map[string]string{"id": uuid.NewV7().String(), "text": "Runner is now set"}, nil, http.StatusAccepted)
		var updated options
		d.must(t, http.MethodGet, path, nil, &updated, http.StatusOK)
		if updated.RunnerEditable || updated.Cwd != cwd {
			t.Fatalf("started session %d: %+v", initial.ID, updated)
		}
		d.must(t, http.MethodPut, path+"/runner", map[string]string{"runnerId": "local"}, nil, http.StatusConflict)
	}
}
