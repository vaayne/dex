package artifact_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/recally-io/dex/internal/artifact"
	"github.com/recally-io/dex/internal/change"
	"github.com/recally-io/dex/internal/engine"
)

func localWorkspaceReader(dataDir string) artifact.WorkspaceReader {
	return func(_ context.Context, caller engine.TaskContext, relPath string, maxBytes int64) ([]byte, error) {
		root, err := os.OpenRoot(filepath.Join(dataDir, "agents", caller.BotID, "workspace"))
		if err != nil {
			return nil, err
		}
		defer func() { _ = root.Close() }()
		info, err := root.Lstat(relPath)
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() || info.Size() > maxBytes {
			return nil, os.ErrInvalid
		}
		f, err := root.Open(relPath)
		if err != nil {
			return nil, err
		}
		defer func() { _ = f.Close() }()
		return io.ReadAll(io.LimitReader(f, maxBytes))
	}
}

func publish(t *testing.T, s *artifact.Service, session int64, args artifact.PublishArgs) artifact.Published {
	t.Helper()
	got, err := s.Publish(t.Context(), engine.TaskContext{BotID: "default"}, session, args)
	if err != nil {
		t.Fatalf("publish %+v: %v", args, err)
	}
	return got
}

func newService(t *testing.T) (*artifact.Service, string) {
	t.Helper()
	data := t.TempDir()
	if err := os.MkdirAll(filepath.Join(data, "agents", "default", "workspace", "out"), 0700); err != nil {
		t.Fatal(err)
	}
	s := artifact.New(data, localWorkspaceReader(data))
	s.Changes = &change.Broker{}
	return s, data
}

func writeSource(t *testing.T, data, rel, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(data, "agents", "default", "workspace", rel), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func readVersion(t *testing.T, s *artifact.Service, id string, n int) string {
	t.Helper()
	_, _, f, err := s.Open("default", id, n)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	body, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func TestUserIteratesOneArtifactAndRenamesItWithoutBreakingLinks(t *testing.T) {
	t.Parallel()
	// Given one Session that publishes out/report.md, changes it, and publishes it again.
	s, data := newService(t)
	writeSource(t, data, "out/report.md", "one")
	first := publish(t, s, 7, artifact.PublishArgs{Path: "out/report.md"})
	writeSource(t, data, "out/report.md", "two")
	second := publish(t, s, 7, artifact.PublishArgs{Path: "out/report.md"})
	// And another Session that publishes the same path.
	other := publish(t, s, 8, artifact.PublishArgs{Path: "out/report.md"})

	// Then the Session gets one Artifact with version 2, and the other Session gets its own.
	if first.ID != second.ID || first.Version != 1 || second.Version != 2 || other.ID == first.ID {
		t.Fatalf("first=%+v second=%+v other=%+v", first, second, other)
	}
	// When the Owner renames it, every earlier Version URL still opens the same bytes.
	if _, err := s.Rename("default", first.ID, "Weekly report"); err != nil {
		t.Fatal(err)
	}
	if got := readVersion(t, s, first.ID, 1); got != "one" {
		t.Fatalf("version 1=%q", got)
	}
	rows, err := s.List("default", artifact.Filter{SessionID: 7})
	if err != nil || len(rows) != 1 || rows[0].Name != "Weekly report" || rows[0].Latest().Number != 2 {
		t.Fatalf("rows=%+v err=%v", rows, err)
	}
	// And an explicit artifactId from another Session adds the next Version.
	third := publish(t, s, 9, artifact.PublishArgs{Path: "out/report.md", ArtifactID: first.ID})
	if third.Version != 3 || third.Name != "Weekly report" {
		t.Fatalf("third=%+v", third)
	}
	if err := s.Delete("default", first.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.Open("default", first.ID, 1); err == nil {
		t.Fatal("deleted Artifact opens")
	}
}

func TestUserKeepsFilesAfterAStopDuringPublishOrUpgrade(t *testing.T) {
	t.Parallel()
	s, data := newService(t)
	artifacts := filepath.Join(data, "agents", "default", "artifacts")
	staging := filepath.Join(data, "agents", "default", ".artifacts-staging")
	// Given two old flat files, one already upgraded before a stop, and a half-staged publish.
	for name, body := range map[string]string{"old.md": "old", "done.md": "done"} {
		if err := os.MkdirAll(artifacts, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(artifacts, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(staging, "half", "1"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	// Simulate a stop after the commit and before the removal of done.md.
	if err := os.WriteFile(filepath.Join(artifacts, "done.md"), []byte("done"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}

	// Then each old file is one Artifact with version 1, the old files are gone, and staging is empty.
	rows, err := s.List("default", artifact.Filter{})
	if err != nil || len(rows) != 2 {
		t.Fatalf("rows=%+v err=%v", rows, err)
	}
	for _, name := range []string{"old.md", "done.md"} {
		_, _, f, err := s.OpenLegacy("default", name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		_ = f.Close()
		if _, err := os.Stat(filepath.Join(artifacts, name)); !os.IsNotExist(err) {
			t.Fatalf("old file %s remains: %v", name, err)
		}
	}
	if _, err := os.Stat(staging); !os.IsNotExist(err) {
		t.Fatalf("staging remains: %v", err)
	}
	// And a later Version never changes what the legacy name returns.
	writeSource(t, data, "old.md", "new")
	publish(t, s, 1, artifact.PublishArgs{Path: "old.md", ArtifactID: rows[0].ID})
	_, v, f, err := s.OpenLegacy("default", rows[0].Versions[0].FileName)
	if err != nil || v.Number != 1 {
		t.Fatalf("legacy version=%+v err=%v", v, err)
	}
	_ = f.Close()
}

func TestUserResolvesOnlyRegularLocalArtifactVersions(t *testing.T) {
	t.Parallel()
	s, data := newService(t)
	writeSource(t, data, "out/report.md", "report")
	got := publish(t, s, 1, artifact.PublishArgs{Path: "out/report.md"})
	want := filepath.Join(data, "agents", "default", "artifacts", got.ID, "1", "file", "report.md")
	if path, err := artifact.ResolveLocalFile(data, "default", got.ID, 1); err != nil || path != want {
		t.Fatalf("resolved %q, %v; want %q", path, err, want)
	}
	// A symlink at the file, the Version, or the Bot level is refused, and so is a host path.
	if err := os.Remove(want); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(data, "agents", "default", "workspace", "out", "report.md"), want); err != nil {
		t.Fatal(err)
	}
	if path, err := artifact.ResolveLocalFile(data, "default", got.ID, 1); err == nil {
		t.Fatalf("resolved a symlink file as %q", path)
	}
	for _, input := range []struct {
		bot, id string
		n       int
	}{{"default", got.ID, 2}, {"default", want, 1}, {"../agents/default", got.ID, 1}, {"default", "../" + got.ID, 1}} {
		if path, err := artifact.ResolveLocalFile(data, input.bot, input.id, input.n); err == nil {
			t.Errorf("resolved %+v as %q", input, path)
		}
	}
}

func TestUserCannotPublishOutsideWorkspaceOrOverTheLimit(t *testing.T) {
	t.Parallel()
	s, data := newService(t)
	workspace := filepath.Join(data, "agents", "default", "workspace")
	outside := filepath.Join(t.TempDir(), "outside.md")
	if err := os.WriteFile(outside, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(workspace, "link")); err != nil {
		t.Fatal(err)
	}
	large := filepath.Join(workspace, "large.bin")
	if err := os.WriteFile(large, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(large, artifact.MaxSize+1); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"../outside.md", outside, "link", "large.bin"} {
		if _, err := s.Publish(t.Context(), engine.TaskContext{BotID: "default"}, 1, artifact.PublishArgs{Path: path}); err == nil {
			t.Fatalf("published %s", path)
		}
	}
	if rows, err := s.List("default", artifact.Filter{}); err != nil || len(rows) != 0 {
		t.Fatalf("rows=%+v err=%v", rows, err)
	}
}
