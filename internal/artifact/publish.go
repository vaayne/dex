package artifact

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"time"
	"uuid"

	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/upload"
)

type Attached struct {
	Upload  engine.Attachment
	Name    string
	Version int
}

// CopyToUploads copies a Version into the Uploads of the Bot. Number 0 selects the latest. If stage
// is set, the copy is only kept when it can reach the working directory of the Session.
func (s *Service) CopyToUploads(id string, number int, botID string, stage func(engine.Attachment) error) (Attached, error) {
	a, err := s.Get(id)
	if err != nil {
		return Attached{}, err
	}
	if number == 0 {
		number = a.Latest().Number
	}
	v, f, err := s.Open(id, number)
	if err != nil {
		return Attached{}, err
	}
	store := upload.New(filepath.Join(s.dataDir, "agents", botID))
	att, err := store.Save(v.FileName, f)
	_ = f.Close()
	if err != nil {
		return Attached{}, err
	}
	if stage != nil {
		if err := stage(att); err != nil {
			return Attached{}, errors.Join(err, store.Remove(att.ID))
		}
	}
	return Attached{Upload: att, Name: a.Name, Version: v.Number}, nil
}

// stagePath returns an unused path inside .staging.
func (s *Service) stagePath() (string, error) {
	if err := s.root.MkdirAll(stagingName, 0o700); err != nil {
		return "", err
	}
	return path.Join(stagingName, uuid.NewV7().String()), nil
}

// commit builds a new Artifact (Version 1) or the next Version in staging. One rename publishes it.
func (s *Service) commit(id string, rec record, v Version, data []byte) error {
	tmp, err := s.stagePath()
	if err != nil {
		return err
	}
	defer func() { _ = s.root.RemoveAll(tmp) }()
	dir, target := tmp, versionDir(id, v.Number)
	if v.Number == 1 {
		dir, target = path.Join(tmp, "1"), id
	}
	if err := s.root.MkdirAll(path.Join(dir, "file"), 0o700); err != nil {
		return err
	}
	if v.Number == 1 {
		if err := s.writeJSON(path.Join(tmp, "artifact.json"), rec); err != nil {
			return err
		}
	}
	// Sync the bytes before the rename. The upgrade removes the only other copy after the commit.
	f, err := s.root.OpenFile(path.Join(dir, "file", v.FileName), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(data)
	if err := errors.Join(werr, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err := s.writeJSON(path.Join(dir, "meta.json"), v); err != nil {
		return err
	}
	if err := s.root.Rename(tmp, target); err != nil {
		return &PublishError{Stage: "commit", Unknown: true, cause: err}
	}
	return nil
}

// Rename changes the label of an Artifact. Earlier links stay valid because they use the ID.
func (s *Service) Rename(id, name string) (Artifact, error) {
	if err := checkName(name); err != nil {
		return Artifact{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	a, err := s.Get(id)
	if err != nil {
		return a, err
	}
	tmp, err := s.stagePath()
	if err != nil {
		return a, err
	}
	defer func() { _ = s.root.RemoveAll(tmp) }()
	if err := s.writeJSON(tmp, record{ProjectID: a.ProjectID, Name: name, LegacyName: a.LegacyName}); err != nil {
		return a, err
	}
	if err := s.root.Rename(tmp, path.Join(id, "artifact.json")); err != nil {
		return a, err
	}
	s.Changes.Publish(change.TopicArtifacts)
	a.Name = name
	return a, nil
}

// Delete removes an Artifact with all its Versions. It moves the directory to staging first, so a
// stop during the removal leaves no partial entry in the list.
func (s *Service) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.Get(id); err != nil {
		return err
	}
	tmp, err := s.stagePath()
	if err != nil {
		return err
	}
	if err := s.root.Rename(id, tmp); err != nil {
		return err
	}
	s.Changes.Publish(change.TopicArtifacts)
	return s.root.RemoveAll(tmp)
}

// PublishDirectory describes the same grant as withToolWorkspace without disclosing its path.
func PublishDirectory(ctx context.Context) string {
	if wd, ok := engine.CLIWorkdirForTool(ctx); ok && !wd.DefaultWorkspace {
		return "CLI cwd"
	}
	return "Bot workspace"
}

// PublishError keeps filesystem and Runner details out of the tool response.
type PublishError struct {
	Stage     string
	Unknown   bool
	directory string
	cause     error
}

// PublishCallerError hides sensitive source and channel errors.
func PublishCallerError(err error) error { return &PublishError{Stage: "caller", cause: err} }

func (e *PublishError) Unwrap() error { return e.cause }

func (e *PublishError) Error() string {
	if e.Unknown {
		return "Artifact commit status unknown. Check artifact_list in the source Session before any retry."
	}
	switch e.Stage {
	case "caller":
		return "Artifact caller check failed, not committed. Check Session access and Artifact service availability."
	case "path":
		return "Artifact path rejected, not committed. Use a relative file path such as studio/mobile.html from the current Runner's " + e.directory + "."
	case "read":
		reason := "failed"
		switch {
		case errors.Is(e.cause, os.ErrNotExist):
			reason = "failed (file not found)"
		case errors.Is(e.cause, os.ErrPermission):
			reason = "failed (access denied)"
		case errors.Is(e.cause, context.DeadlineExceeded):
			reason = "timed out"
		}
		return "Runner read " + reason + ", not committed. Check Runner availability and the relative path in the " + e.directory + ". Use a regular file of at most 20 MiB."
	case "target":
		return "Artifact target check failed, not committed. Verify the Artifact ID and Version. The Artifact and Session must have the same project."
	default:
		return "Artifact commit failed, not committed. Check Artifact storage before retrying."
	}
}

// Publish stores the working directory file as a new Version. The Version goes to the Artifact in
// args.ArtifactID, else to the Artifact that this Session published from the same path before, else
// to a new Artifact named like the file. Each publish makes a Version, also when the bytes did not
// change. The name of an existing Artifact does not change.
func (s *Service) Publish(ctx context.Context, caller engine.TaskContext, sessionID int64, args PublishArgs) (Published, error) {
	fail := func(stage string, cause error) (Published, error) {
		return Published{}, &PublishError{Stage: stage, directory: PublishDirectory(ctx), cause: cause}
	}
	if !filepath.IsLocal(args.Path) || args.Path == "." {
		return fail("path", ErrInvalidName)
	}
	sourcePath := filepath.ToSlash(filepath.Clean(args.Path))
	fileName := filepath.Base(args.Path)
	if err := checkName(fileName); err != nil {
		return fail("path", err)
	}
	if args.ArtifactID != "" {
		if err := checkID(args.ArtifactID); err != nil {
			return fail("target", err)
		}
	}
	data, err := s.readWorkspace(ctx, caller, args.Path, MaxSize)
	if err != nil {
		return fail("read", err)
	}
	if len(data) > MaxSize {
		return fail("read", errors.New("publish a regular file of at most 20 MiB"))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	id := args.ArtifactID
	if id == "" {
		if id, err = s.sessionArtifact(sessionID, sourcePath); err != nil {
			return fail("target", err)
		}
	}
	rec := record{ProjectID: args.ProjectID, Name: fileName}
	v := Version{
		Number: 1, FileName: fileName, Size: int64(len(data)), MimeType: mimeOf(fileName, data), BotID: caller.BotID,
		SessionID: sessionID, RequestID: caller.SourceRequestID, Source: sourcePath, CreatedAt: time.Now().UTC(),
	}
	if id == "" {
		id = uuid.NewV7().String()
	} else {
		existing, err := s.Get(id)
		if err != nil {
			return fail("target", err)
		}
		if existing.ProjectID != args.ProjectID {
			return fail("target", errors.New("artifact and session must have the same project"))
		}
		rec.Name, v.Number = existing.Name, existing.Latest().Number+1
	}
	if err := s.commit(id, rec, v, data); err != nil {
		if _, ok := errors.AsType[*PublishError](err); ok {
			return Published{}, err
		}
		return fail("commit", err)
	}
	s.Changes.Publish(change.TopicArtifacts)
	return Published{ID: id, Version: v.Number, Name: rec.Name, Size: v.Size, URL: VersionURL(id, v.Number), Body: data, FileName: fileName}, nil
}

// sessionArtifact finds the Artifact of the most recent publish from this Session and path.
func (s *Service) sessionArtifact(sessionID int64, sourcePath string) (string, error) {
	match := func(v Version) bool { return v.SessionID == sessionID && v.Source == sourcePath }
	groups, err := s.scan("*/*/meta.json", match)
	var id string
	var latest time.Time
	for artifactID, versions := range groups {
		for _, v := range versions {
			if match(v) && (id == "" || v.CreatedAt.After(latest)) {
				id, latest = artifactID, v.CreatedAt
			}
		}
	}
	return id, err
}
