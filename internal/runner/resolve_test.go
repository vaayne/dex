package runner_test

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/runner"
)

func TestResolveRunner(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := db.Open(ctx, filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	q := sqlc.New(conn)

	for _, r := range []sqlc.CreateRunnerParams{
		{ID: "mac-mini", Name: "Mac Mini", Kind: string(runner.KindSSH), Config: `{"host":"macmini"}`, CreatedAt: 1, UpdatedAt: 1},
		{ID: "dev-1", Name: "Dev Box", Kind: string(runner.KindSSH), Config: `{"host":"dev1"}`, CreatedAt: 2, UpdatedAt: 2},
		{ID: "dev-2", Name: "dev box", Kind: string(runner.KindSSH), Config: `{"host":"dev2"}`, CreatedAt: 3, UpdatedAt: 3},
		{ID: "alias-target", Name: "mac-mini", Kind: string(runner.KindRunner), Config: "{}", CreatedAt: 4, UpdatedAt: 4},
	} {
		if _, err := q.CreateRunner(ctx, r); err != nil {
			t.Fatal(err)
		}
	}

	if res, err := runner.ResolveRunner(ctx, q, "  "); err != nil || res.ID != "" {
		t.Fatalf("blank = %+v, %v", res, err)
	}
	if res, err := runner.ResolveRunner(ctx, q, " LOCAL "); err != nil || res.ID != runner.LocalID || res.Kind != runner.KindLocal {
		t.Fatalf("local = %+v, %v", res, err)
	}
	// Exact ID takes precedence over another Runner's name.
	if res, err := runner.ResolveRunner(ctx, q, "mac-mini"); err != nil || res.ID != "mac-mini" || res.Name != "Mac Mini" {
		t.Fatalf("exact ID = %+v, %v", res, err)
	}
	if res, err := runner.ResolveRunner(ctx, q, " mac mini "); err != nil || res.ID != "mac-mini" {
		t.Fatalf("unique name = %+v, %v", res, err)
	}
	if _, err := runner.ResolveRunner(ctx, q, "DEV BOX"); !errors.Is(err, runner.ErrAmbiguous) {
		t.Fatalf("ambiguous err = %v", err)
	}
	if _, err := runner.ResolveRunner(ctx, q, "missing"); !errors.Is(err, runner.ErrNotFound) {
		t.Fatalf("missing err = %v", err)
	}
}
