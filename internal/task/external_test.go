package task_test

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/db/sqlc"
	tasksvc "github.com/vaayne/dex/internal/task"
)

type githubTransport func(*http.Request) (*http.Response, error)

func (f githubTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestUserWaitsForPullRequestAcrossRestarts(t *testing.T) {
	// Given a public PR with no reviews. Only the external GitHub boundary is synthetic.
	conn, _, svc := openBoardTest(t)
	ctx := t.Context()
	row := createBoardTestTask(t, svc, "Review", tasksvc.StatusInProgress)
	reviews := "[]"
	status := http.StatusOK
	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()
	http.DefaultTransport = githubTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "api.github.com" || r.Method != http.MethodGet || r.Header.Get("Authorization") != "" {
			return nil, errors.New("unexpected request")
		}
		body := `{"state":"open","head":{"sha":"abc"}}`
		switch r.URL.Path {
		case "/repos/a/b/pulls/1":
		case "/repos/a/b/pulls/1/reviews":
			body = reviews
		default:
			return nil, errors.New("unexpected endpoint")
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	wait := tasksvc.ExternalWait{Target: "Maintainer", Reason: "Review", PullRequest: new("https://github.com/a/b/pull/1")}
	card, err := svc.UpdateTask(ctx, row.ID, tasksvc.UpdateParams{ExternalWait: &wait})
	if err != nil {
		t.Fatal(err)
	}
	var wakes []int64
	svc = tasksvc.New(conn, func(id int64) { wakes = append(wakes, id) })
	at := time.UnixMilli(card.Task.NextCheckAt.Int64)
	// When checks pass the Monitor lifetime and run limit, only a new review resumes delivery.
	for i := range 103 {
		if i == 1 {
			status = http.StatusServiceUnavailable
		} else {
			status = http.StatusOK
		}
		if i == 102 {
			reviews = `[{"id":123}]`
		}
		if err := svc.ReconcileDue(ctx, at); err != nil {
			t.Fatal(err)
		}
		detail, err := svc.Detail(ctx, row.ID)
		if err != nil {
			t.Fatal(err)
		}
		if i < 102 {
			at = at.Add(24 * time.Hour)
			if len(wakes) != 0 || len(detail.Blockers) != 1 || detail.Blockers[0].NextCheckAt != at.UnixMilli() || (detail.Blockers[0].CheckError != "") != (i == 1) {
				t.Fatalf("check %d: %+v, wakes %v", i, detail.Blockers, wakes)
			}
		} else if len(detail.Blockers) != 0 {
			t.Fatal("review did not clear wait")
		}
	}
	// Then only the original delivery receives the change.
	if len(wakes) != 1 || wakes[0] != row.ResponsibleSessionID.Int64 {
		t.Fatalf("wakes %v", wakes)
	}
}

func TestUserReplacesAnExternalWait(t *testing.T) {
	t.Parallel()
	conn, _, svc := openBoardTest(t)
	ctx := t.Context()
	row := createBoardTestTask(t, svc, "Review", tasksvc.StatusInProgress)
	wait := tasksvc.ExternalWait{Target: "Maintainer", Reason: "Review", PullRequest: new("https://github.com/a/b/pull/1;echo")}
	if _, err := svc.UpdateTask(ctx, row.ID, tasksvc.UpdateParams{ExternalWait: &wait}); !errors.Is(err, tasksvc.ErrInvalid) {
		t.Fatalf("invalid URL: %v", err)
	}
	wait.PullRequest = new("https://github.com/a/b/pull/1")
	wait.IntervalHours = new(int64(0))
	card, err := svc.UpdateTask(ctx, row.ID, tasksvc.UpdateParams{ExternalWait: &wait})
	if err != nil || card.Task.NextCheckAt.Valid || len(card.Blockers) != 1 {
		t.Fatalf("disabled: %+v %v", card, err)
	}
	if _, err := tasksvc.TouchProgress(ctx, sqlc.New(conn), card.Task, time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if err := svc.ReconcileDue(ctx, time.Now().AddDate(1, 0, 0)); err != nil {
		t.Fatal(err)
	}
	detail, err := svc.Detail(ctx, row.ID)
	if err != nil || detail.Task.NextCheckAt.Valid || detail.State(detail.Task) != "waiting" {
		t.Fatalf("manual: %+v %v", detail, err)
	}
	moved, err := svc.UpdateTask(ctx, row.ID, tasksvc.UpdateParams{AssigneeBotID: new("other")})
	if err != nil || len(moved.Blockers) != 0 || moved.Task.Generation == row.Generation {
		t.Fatalf("reassigned: %+v %v", moved, err)
	}
	if _, err := svc.UpdateTask(ctx, row.ID, tasksvc.UpdateParams{ResumeExternal: true}); !errors.Is(err, tasksvc.ErrConflict) {
		t.Fatalf("stale resume: %v", err)
	}
}

func TestUserChangesWaitWhileGitHubResponds(t *testing.T) {
	// Given a due check for an old wait.
	_, _, svc := openBoardTest(t)
	ctx := t.Context()
	row := createBoardTestTask(t, svc, "Review", tasksvc.StatusInProgress)
	wait := tasksvc.ExternalWait{Target: "Maintainer", Reason: "Review", PullRequest: new("https://github.com/a/b/pull/1")}
	card, err := svc.UpdateTask(ctx, row.ID, tasksvc.UpdateParams{ExternalWait: &wait})
	if err != nil {
		t.Fatal(err)
	}
	// When the Owner replaces the condition during the request.
	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()
	http.DefaultTransport = githubTransport(func(r *http.Request) (*http.Response, error) {
		_, err := svc.UpdateTask(r.Context(), row.ID, tasksvc.UpdateParams{ExternalWait: &tasksvc.ExternalWait{Target: "Vendor", Reason: "Deploy"}})
		if err != nil {
			return nil, err
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"state":"closed"}`))}, nil
	})
	if err := svc.ReconcileDue(ctx, time.UnixMilli(card.Task.NextCheckAt.Int64)); err != nil {
		t.Fatal(err)
	}
	// Then a late close cannot release the replacement.
	detail, err := svc.Detail(ctx, row.ID)
	if err != nil || len(detail.Blockers) != 1 || detail.Blockers[0].ExternalWait.Target != "Vendor" || detail.Task.NextCheckAt.Valid {
		t.Fatalf("replacement: %+v %v", detail, err)
	}
}
