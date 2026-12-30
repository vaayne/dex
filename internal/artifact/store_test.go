package artifact_test

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/artifact"
	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/engine"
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
	return publishAs(t, s, "default", session, args)
}

func publishAs(t *testing.T, s *artifact.Service, bot string, session int64, args artifact.PublishArgs) artifact.Published {
	t.Helper()
	got, err := s.Publish(t.Context(), engine.TaskContext{BotID: bot}, session, args)
	if err != nil {
		t.Fatalf("publish %+v: %v", args, err)
	}
	return got
}

func newService(t *testing.T) (*artifact.Service, string) {
	t.Helper()
	data := t.TempDir()
	for _, bot := range []string{"default", "other"} {
		if err := os.MkdirAll(filepath.Join(data, "agents", bot, "workspace", "out"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	s := artifact.New(data, localWorkspaceReader(data))
	s.Changes = &change.Broker{}
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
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
	_, f, err := s.Open(id, n)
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
	if _, err := s.Rename(first.ID, "Weekly report"); err != nil {
		t.Fatal(err)
	}
	if got := readVersion(t, s, first.ID, 1); got != "one" {
		t.Fatalf("version 1=%q", got)
	}
	rows, err := s.List(artifact.Filter{SessionID: 7})
	if err != nil || len(rows) != 1 || rows[0].Name != "Weekly report" || rows[0].Latest().Number != 2 {
		t.Fatalf("rows=%+v err=%v", rows, err)
	}
	if err := os.WriteFile(filepath.Join(data, "agents", "other", "workspace", "out", "report.md"), []byte("three"), 0600); err != nil {
		t.Fatal(err)
	}
	// And another Bot in another Session adds the next Version to the same Artifact.
	third := publishAs(t, s, "other", 9, artifact.PublishArgs{Path: "out/report.md", ArtifactID: first.ID})
	if third.Version != 3 || third.Name != "Weekly report" {
		t.Fatalf("third=%+v", third)
	}
	got, err := s.Get(first.ID)
	if err != nil || len(got.Versions) != 3 || got.Versions[0].BotID != "default" || got.Versions[2].BotID != "other" || got.Versions[2].SessionID != 9 {
		t.Fatalf("artifact=%+v err=%v", got, err)
	}
	if rows, err := s.List(artifact.Filter{BotID: "other"}); err != nil || len(rows) != 1 || rows[0].ID != first.ID {
		t.Fatalf("rows of other=%+v err=%v", rows, err)
	}
	if err := s.Delete(first.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Open(first.ID, 1); err == nil {
		t.Fatal("deleted Artifact opens")
	}
}

func TestUserKeepsFilesAfterAStopDuringPublishOrUpgrade(t *testing.T) {
	t.Parallel()
	data := t.TempDir()
	artifacts := filepath.Join(data, "agents", "default", "artifacts")
	staging := filepath.Join(data, "artifacts", ".staging")
	// Given two old flat files of one Bot, a second Bot with the same file name, and a half-staged publish.
	if err := os.MkdirAll(artifacts, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(data, "agents", "other", "artifacts"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"old.md": "old", "done.md": "done"} {
		if err := os.WriteFile(filepath.Join(artifacts, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(data, "agents", "other", "artifacts", "old.md"), []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(staging, "half", "1"), 0700); err != nil {
		t.Fatal(err)
	}
	s := artifact.New(data, localWorkspaceReader(data))
	s.Changes = &change.Broker{}
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	// Simulate a stop after the commit and before the removal of done.md.
	if err := os.WriteFile(filepath.Join(artifacts, "done.md"), []byte("done"), 0600); err != nil {
		t.Fatal(err)
	}
	s2 := artifact.New(data, localWorkspaceReader(data))
	s2.Changes = &change.Broker{}
	if err := s2.Start(); err != nil {
		t.Fatal(err)
	}

	// Then each old file is one Artifact with version 1, keyed by its Bot, and the old files are gone.
	rows, err := s2.List(artifact.Filter{})
	if err != nil || len(rows) != 3 {
		t.Fatalf("rows=%+v err=%v", rows, err)
	}
	for _, key := range [][3]string{{"default", "old.md", "old"}, {"default", "done.md", "done"}, {"other", "old.md", "other"}} {
		v, f, err := s2.OpenLegacy(key[0], key[1])
		if err != nil {
			t.Fatalf("%v: %v", key, err)
		}
		body, _ := io.ReadAll(f)
		_ = f.Close()
		if string(body) != key[2] || v.BotID != key[0] || v.Number != 1 {
			t.Fatalf("%v: version=%+v body=%q", key, v, body)
		}
		if _, err := os.Stat(filepath.Join(data, "agents", key[0], "artifacts", key[1])); !os.IsNotExist(err) {
			t.Fatalf("old file %v remains: %v", key, err)
		}
	}
	if _, err := os.Stat(filepath.Join(staging, "half")); !os.IsNotExist(err) {
		t.Fatalf("staging remains: %v", err)
	}
	// And a later Version never changes what the legacy name returns.
	if err := os.MkdirAll(filepath.Join(data, "agents", "default", "workspace"), 0700); err != nil {
		t.Fatal(err)
	}
	writeSource(t, data, "old.md", "new")
	publish(t, s2, 1, artifact.PublishArgs{Path: "old.md", ArtifactID: rows[0].ID})
	for _, row := range rows {
		if v, f, err := s2.OpenLegacy(row.Versions[0].BotID, row.Versions[0].FileName); err != nil || v.Number != 1 {
			t.Fatalf("legacy version=%+v err=%v", v, err)
		} else {
			_ = f.Close()
		}
	}
}

func TestUpgradeErrorStopsStartAndKeepsOldFiles(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	data := t.TempDir()
	artifacts := filepath.Join(data, "agents", "default", "artifacts")
	if err := os.MkdirAll(artifacts, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(artifacts, "keep.md"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	// A read-only store directory makes the commit fail.
	if err := os.MkdirAll(filepath.Join(data, "artifacts"), 0700); err != nil {
		t.Fatal(err)
	}
	s := artifact.New(data, localWorkspaceReader(data))
	if err := os.Chmod(filepath.Join(data, "artifacts"), 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(data, "artifacts"), 0700) })
	if err := s.Start(); err == nil {
		t.Fatal("Start succeeded although the upgrade failed")
	}
	if body, err := os.ReadFile(filepath.Join(artifacts, "keep.md")); err != nil || string(body) != "keep" {
		t.Fatalf("old file=%q err=%v", body, err)
	}
}

func TestNewStoreListsNothingAndResolvesOnlyRegularLocalVersions(t *testing.T) {
	t.Parallel()
	s, data := newService(t)
	if rows, err := s.List(artifact.Filter{}); err != nil || len(rows) != 0 {
		t.Fatalf("rows=%+v err=%v", rows, err)
	}
	writeSource(t, data, "out/report.md", "report")
	got := publish(t, s, 1, artifact.PublishArgs{Path: "out/report.md"})
	want := filepath.Join(data, "artifacts", got.ID, "1", "file", "report.md")
	if path, err := artifact.ResolveLocalFile(data, got.ID, 1); err != nil || path != want {
		t.Fatalf("resolved %q, %v; want %q", path, err, want)
	}
	// A symlink out of the store is refused, and so is a host path.
	if err := os.Remove(want); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(data, "agents", "default", "workspace", "out", "report.md"), want); err != nil {
		t.Fatal(err)
	}
	if path, err := artifact.ResolveLocalFile(data, got.ID, 1); err == nil {
		t.Fatalf("resolved a symlink file as %q", path)
	}
	for _, input := range []struct {
		id string
		n  int
	}{{got.ID, 2}, {want, 1}, {"../" + got.ID, 1}} {
		if path, err := artifact.ResolveLocalFile(data, input.id, input.n); err == nil {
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
	if rows, err := s.List(artifact.Filter{}); err != nil || len(rows) != 0 {
		t.Fatalf("rows=%+v err=%v", rows, err)
	}
	for _, size := range []int64{artifact.MaxSize - 1, artifact.MaxSize} {
		if err := os.Truncate(large, size); err != nil {
			t.Fatal(err)
		}
		if got := publish(t, s, 1, artifact.PublishArgs{Path: "large.bin"}); got.Size != size {
			t.Fatalf("size=%d, want %d", got.Size, size)
		}
	}
}

func TestLatestFromRequestSelectsMatchingRequestOnly(t *testing.T) {
	t.Parallel()
	s, data := newService(t)
	if _, _, err := s.LatestFromRequest(""); !errors.Is(err, artifact.ErrNotFound) {
		t.Fatalf("empty requestID err=%v, want ErrNotFound", err)
	}
	if _, _, err := s.LatestFromRequest("missing"); !errors.Is(err, artifact.ErrNotFound) {
		t.Fatalf("missing requestID err=%v, want ErrNotFound", err)
	}
	writeSource(t, data, "report.html", "<h1>v1</h1>")
	v1, err := s.Publish(t.Context(), engine.TaskContext{BotID: "default", SourceRequestID: "req-1"}, 1, artifact.PublishArgs{Path: "report.html"})
	if err != nil {
		t.Fatal(err)
	}
	writeSource(t, data, "report.html", "<h1>v2</h1>")
	v2, err := s.Publish(t.Context(), engine.TaskContext{BotID: "default", SourceRequestID: "req-2"}, 1, artifact.PublishArgs{Path: "report.html", ArtifactID: v1.ID})
	if err != nil {
		t.Fatal(err)
	}
	writeSource(t, data, "extra.html", "<h1>extra</h1>")
	v3, err := s.Publish(t.Context(), engine.TaskContext{BotID: "default", SourceRequestID: "req-2"}, 1, artifact.PublishArgs{Path: "extra.html"})
	if err != nil {
		t.Fatal(err)
	}
	// req-1 must return v1, never the newer v2 published by req-2 on the same Artifact.
	id, got, err := s.LatestFromRequest("req-1")
	if err != nil || id != v1.ID || got.Number != 1 || got.FileName != "report.html" {
		t.Fatalf("req-1 got (%q, %+v, %v), want (%q, v1)", id, got, err, v1.ID)
	}
	// req-2 published v2 then v3; the newest publish for req-2 wins.
	id, got, err = s.LatestFromRequest("req-2")
	if err != nil || id != v3.ID || got.Number != 1 || got.FileName != "extra.html" {
		t.Fatalf("req-2 got (%q, %+v, %v), want (%q, v1; v2=%+v)", id, got, err, v3.ID, v2)
	}
}

func TestUserPublishesOnlyWithinOneProject(t *testing.T) {
	t.Parallel()
	// Given a renamed file and a newer file without a Project.
	s, data := newService(t)
	const path = "out/report.md"
	writeSource(t, data, path, "one")
	first := publish(t, s, 1, artifact.PublishArgs{Path: path, ProjectID: "atlas"})
	if _, err := s.Rename(first.ID, "Report"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "agents", "other", "workspace", path), []byte("two"), 0600); err != nil {
		t.Fatal(err)
	}
	second := publishAs(t, s, "other", 2, artifact.PublishArgs{Path: path, ProjectID: "atlas", ArtifactID: first.ID})
	direct := publish(t, s, 3, artifact.PublishArgs{Path: path})
	// When a Session supplies the ID or reuses its path, a mismatch must fail.
	for _, tc := range []struct {
		session     int64
		project, id string
	}{{1, "", ""}, {1, "beta", ""}, {3, "atlas", ""}, {3, "atlas", direct.ID}, {3, "", first.ID}, {3, "beta", first.ID}} {
		if _, err := s.Publish(t.Context(), engine.TaskContext{BotID: "default"}, tc.session, artifact.PublishArgs{Path: path, ProjectID: tc.project, ArtifactID: tc.id}); err == nil {
			t.Fatalf("accepted %+v", tc)
		}
	}
	// Then the filter matches the first publisher before the limit and returns both Versions.
	rows, err := s.List(artifact.Filter{BotID: "default", ProjectID: "atlas", Limit: 1})
	if err != nil || len(rows) != 1 || rows[0].ProjectID != "atlas" || rows[0].Name != "Report" || rows[0].Latest().SessionID != 2 || rows[0].Latest().BotID != "other" || rows[0].Versions[0].SessionID != 1 || second.Version != 2 || second.URL == first.URL || readVersion(t, s, first.ID, 1) != "one" || readVersion(t, s, first.ID, 2) != "two" {
		t.Fatalf("rows=%+v err=%v", rows, err)
	}
	rows, err = s.List(artifact.Filter{ProjectID: "none"})
	if err != nil || len(rows) != 1 || rows[0].ID != direct.ID {
		t.Fatalf("direct=%+v err=%v", rows, err)
	}
}

func TestUserRecoversFromAbsoluteArtifactPath(t *testing.T) {
	t.Parallel()
	// Given a source file and a Runner that can go offline.
	data := t.TempDir()
	const rel = "studio/mobile.html"
	dir := filepath.Join(data, "agents", "default", "workspace")
	if err := os.MkdirAll(filepath.Join(dir, "studio"), 0700); err != nil {
		t.Fatal(err)
	}
	writeSource(t, data, rel, "synthetic")
	reads := 0
	offline := errors.New("offline private-runner")
	s := artifact.New(data, func(ctx context.Context, c engine.TaskContext, p string, n int64) ([]byte, error) {
		reads++
		if reads == 1 {
			return nil, offline
		}
		return localWorkspaceReader(data)(ctx, c, p, n)
	})
	s.Changes = &change.Broker{}
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	run := func(p string) error {
		_, err := s.Publish(t.Context(), engine.TaskContext{BotID: "default"}, 1, artifact.PublishArgs{Path: p})
		return err
	}
	// When the source path is absolute, even inside the workspace, reject it before reading.
	for _, p := range []string{"/mnt/data/T312/mobile.html", filepath.Join(dir, rel)} {
		if err := run(p); !errors.Is(err, artifact.ErrInvalidName) || reads != 0 || !strings.Contains(err.Error(), "Bot workspace") || !strings.Contains(err.Error(), rel) || strings.Contains(err.Error(), p) {
			t.Errorf("absolute path: reads=%d error=%v", reads, err)
		}
	}
	// Then the relative path reaches the Runner. Preserve causes without exposing private details.
	for _, tc := range []struct {
		path  string
		cause error
	}{{rel, offline}, {"private-missing", os.ErrNotExist}} {
		if err := run(tc.path); !errors.Is(err, tc.cause) || !strings.Contains(err.Error(), "Runner read") || strings.Contains(err.Error(), "private") {
			t.Errorf("read: %v", err)
		}
	}
	if err := os.WriteFile(filepath.Join(data, "artifacts", ".staging"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := run(rel); err == nil || !strings.Contains(err.Error(), "commit") || !strings.Contains(err.Error(), "not committed") || strings.Contains(err.Error(), ".staging") {
		t.Errorf("staging: %v", err)
	}
	if err := os.Remove(filepath.Join(data, "artifacts", ".staging")); err != nil {
		t.Fatal(err)
	}
	// Discard the response. Find the committed Version without another publish.
	if err := run(rel); err != nil {
		t.Fatal(err)
	}
	rows, err := s.List(artifact.Filter{SessionID: 1})
	if err != nil || len(rows) != 1 || rows[0].Latest().Number != 1 || readVersion(t, s, rows[0].ID, 1) != "synthetic" {
		t.Fatalf("recovery: %+v %v", rows, err)
	}
	// A conflict at rename must not invite an automatic retry.
	conflict := filepath.Join(data, "artifacts", rows[0].ID, "2")
	if err := os.WriteFile(conflict, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := run(rel); err == nil || !strings.Contains(err.Error(), "unknown") || !strings.Contains(err.Error(), "artifact_list") {
		t.Errorf("rename: %v", err)
	}
	if err := os.Remove(conflict); err != nil {
		t.Fatal(err)
	}
	if next := publish(t, s, 1, artifact.PublishArgs{Path: rel}); next.ID != rows[0].ID || next.Version != 2 {
		t.Fatal("intentional repeat must add v2")
	}
}
