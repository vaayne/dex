package ai

import (
	"bytes"
	"compress/gzip"
	"context"
	"embed"
	"encoding/json/v2"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
)

//go:embed catalog/*.json.gz
var embeddedCatalog embed.FS

func (file modelsDevCacheFile) usable() bool {
	// Version 3 lost audio-only input metadata. Its chat bindings cannot be repaired offline.
	return len(file.Models) > 0 && (file.Version == 1 || file.Version == 2 ||
		(file.Version == 5 || file.Version == modelsDevCacheVersion) && len(file.Providers) > 0 && file.FetchedAt > 0)
}

func modelsDevClient() *http.Client {
	return &http.Client{Timeout: modelsDevFetchTimeout, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
}

const catalogCacheLimit = 32 << 20

func readCatalog(r io.Reader) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(r, catalogCacheLimit+1))
	if len(raw) > catalogCacheLimit {
		return nil, errors.New("models.dev snapshot is too large")
	}
	return raw, err
}

func readCatalogFile(path string) ([]byte, error) {
	f, err := os.Open(path) //nolint:gosec // The host supplies the cache file path.
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readCatalog(f)
}

var embeddedModelsDev = sync.OnceValues(func() (modelsDevCacheFile, bool) {
	var latest modelsDevCacheFile
	for _, name := range []string{"catalog/fallback.json.gz", "catalog/build.json.gz"} {
		encoded, err := embeddedCatalog.ReadFile(name)
		if err != nil {
			continue
		}
		gz, err := gzip.NewReader(bytes.NewReader(encoded))
		if err != nil {
			continue
		}
		raw, err := readCatalog(gz)
		_ = gz.Close()
		var file modelsDevCacheFile
		if err != nil || json.Unmarshal(raw, &file) != nil {
			continue
		}
		// The bundled v4 fallback still supplies offline chat and audio. It lacks
		// image entries, so it must never suppress a full refresh.
		if name == "catalog/fallback.json.gz" && file.Version == 4 {
			file.Version, file.FetchedAt, file.ETag = modelsDevCacheVersion, 1, ""
		}
		if file.Version == modelsDevCacheVersion && file.usable() && file.FetchedAt > latest.FetchedAt {
			latest = file
		}
	}
	// The embedded fallback predates this Pi 1.12 model. Never amend a live directory response.
	const id = "gemini-robotics-er-2-preview"
	if latest.FetchedAt > 0 && !slices.ContainsFunc(latest.Models, func(m CatalogModel) bool { return m.Provider == "google" && m.ModelID == id }) {
		latest.Models = append(latest.Models, CatalogModel{
			Provider: "google", ModelID: id, ID: "google/" + id, Name: "Gemini Robotics-ER 2 Preview",
			ContextWindow: 131072, MaxOutputTokens: 65536, Reasoning: true, Input: []string{ModelInputText, ModelInputImage},
			MaxThinking: ThinkingLevelHigh, ThinkingLevelMap: ThinkingLevelMap{ThinkingOff: nil},
		})
	}
	return latest, latest.FetchedAt > 0
})

// BuildModelsDevSnapshot updates the ignored build resource, using an embedded
// snapshot when the directory is offline.
func BuildModelsDevSnapshot(ctx context.Context, path string) error {
	s := Catalog{url: DefaultModelsDevURL, client: modelsDevClient()}
	if !s.SyncIfStale(ctx) {
		if _, ok := embeddedModelsDev(); ok {
			slog.Info("Using the embedded models.dev snapshot")
			return nil
		}
		return errors.New("models.dev is unavailable and no valid snapshot is embedded")
	}
	snap := s.snap.Load()
	raw, err := json.Marshal(modelsDevCacheFile{Version: modelsDevCacheVersion, ETag: snap.etag,
		FetchedAt: snap.fetchedAt.UnixMilli(), Models: snap.models, Providers: snap.providers})
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), "models-dev-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	gz := gzip.NewWriter(f)
	_, writeErr := gz.Write(raw)
	if err := errors.Join(writeErr, gz.Close(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func (c *Catalog) Directory() []CatalogProvider {
	out := []CatalogProvider{}
	if c != nil {
		if snap := c.snap.Load(); snap != nil {
			for _, p := range snap.providers {
				p.Env = slices.Clone(p.Env)
				out = append(out, directoryProtocol(p))
			}
		}
	}
	return out
}
