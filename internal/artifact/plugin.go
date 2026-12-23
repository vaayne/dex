package artifact

import (
	"bytes"
	"context"
	"errors"
	"mime"
	"strings"
	"time"
	"uuid"

	"github.com/vaayne/dex/internal/change"
)

const (
	MaxPluginFileSize  = 10 << 20
	pluginByteQuota    = 50 << 20
	pluginVersionQuota = 256
)

type PluginPublishArgs struct {
	Title, Filename, ContentType, ArtifactID string
	Content                                  []byte
}

// PluginPublication identifies the stored Version.
type PluginPublication struct {
	ID      string `json:"id"`
	Version int    `json:"version"`
	URL     string `json:"url"`
}

// PublishPlugin stores bytes from a plugin call. Owner identifies one installation.
// Plugin-owned Versions count against the name's quota until the Owner deletes them.
func (s *Service) PublishPlugin(ctx context.Context, plugin, owner, botID string, args PluginPublishArgs) (PluginPublication, error) {
	if plugin == "" || owner == "" || botID == "" {
		return PluginPublication{}, errors.New("publication requires a plugin installation and Bot")
	}
	if len(args.Content) > MaxPluginFileSize {
		return PluginPublication{}, errors.New("plugin Artifact exceeds 10 MiB")
	}
	if err := errors.Join(checkName(args.Title), checkName(args.Filename)); err != nil {
		return PluginPublication{}, err
	}
	contentType := mimeOf(args.Filename, args.Content)
	if args.ContentType != "" {
		mediaType, params, err := mime.ParseMediaType(args.ContentType)
		if err != nil || len(args.ContentType) > 255 || !strings.Contains(mediaType, "/") {
			return PluginPublication{}, errors.New("invalid plugin Artifact content type")
		}
		contentType = mime.FormatMediaType(mediaType, params)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return PluginPublication{}, err
	}
	id := args.ArtifactID
	rec := record{Name: args.Title}
	next := 1
	if id != "" {
		first, err := readVersion(s.root, id, 1)
		if err != nil || first.PluginOwner != owner {
			return PluginPublication{}, ErrNotFound
		}
		existing, err := s.Get(id)
		if err != nil {
			return PluginPublication{}, err
		}
		rec.Name, next = existing.Name, existing.Latest().Number+1
	}

	groups, err := s.scan("*/*/meta.json", func(v Version) bool { return v.PluginName == plugin })
	if err != nil {
		return PluginPublication{}, err
	}
	var used int64
	var count int
	for groupID, versions := range groups {
		for _, v := range versions {
			if v.PluginName != plugin {
				continue
			}
			used += v.Size
			count++
			// An ID-free retry matches the first Version created by this Bot.
			matchingGroup := id == groupID || id == "" && v.Number == 1 && v.BotID == botID
			if v.PluginOwner != owner || !matchingGroup ||
				v.PublishTitle != args.Title || v.FileName != args.Filename ||
				v.MimeType != contentType || v.Size != int64(len(args.Content)) {
				continue
			}
			data, err := s.root.ReadFile(versionDir(groupID, v.Number) + "/file/" + v.FileName)
			if err != nil {
				return PluginPublication{}, err
			}
			if bytes.Equal(data, args.Content) {
				return PluginPublication{ID: groupID, Version: v.Number, URL: VersionURL(groupID, v.Number)}, nil
			}
		}
	}
	if used+int64(len(args.Content)) > pluginByteQuota || count >= pluginVersionQuota {
		return PluginPublication{}, errors.New("plugin Artifact quota exceeded")
	}
	if err := ctx.Err(); err != nil {
		return PluginPublication{}, err
	}
	if id == "" {
		id = uuid.NewV7().String()
	}
	v := Version{
		Number: next, FileName: args.Filename, Size: int64(len(args.Content)), MimeType: contentType, BotID: botID,
		PluginName: plugin, PluginOwner: owner, PublishTitle: args.Title, CreatedAt: time.Now().UTC(),
	}
	if err := s.commit(id, rec, v, args.Content); err != nil {
		return PluginPublication{}, err
	}
	s.Changes.Publish(change.TopicArtifacts)
	return PluginPublication{ID: id, Version: v.Number, URL: VersionURL(id, v.Number)}, nil
}

// CheckPluginVersion accepts only a Version published by the current installation.
func (s *Service) CheckPluginVersion(owner, id string, number int) error {
	v, f, err := s.Open(id, number)
	if err != nil {
		return ErrNotFound
	}
	_ = f.Close()
	if owner == "" || v.PluginOwner != owner {
		return ErrNotFound
	}
	return nil
}
