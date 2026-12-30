// Package artifact stores immutable Versions of the files that Bots hand to the Owner.
//
// The directory <data dir>/artifacts is the only record, for all Bots. Every access goes through
// one os.Root, so no path or symlink leaves it. This package owns the layout:
//
//	<artifact id>/artifact.json      name, legacyName
//	<artifact id>/<n>/meta.json      the Version metadata, with the Bot and Session that published it
//	<artifact id>/<n>/file/<name>    the bytes
//	.staging/                        every change is built here and committed with one rename
//
// List and lookup scan the meta.json files. If the scan is slow at tens of thousands of Versions,
// add a read-only index. The directory stays the source of truth.
package artifact

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"uuid"

	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/engine"
)

const (
	MaxSize     = 20 << 20
	dirName     = "artifacts"
	stagingName = ".staging"
)

var (
	ErrInvalidName = errors.New("invalid artifact name")
	ErrNotFound    = errors.New("artifact not found")
)

// Version is one immutable publish. Number starts at 1.
type Version struct {
	Number    int       `json:"-"`
	FileName  string    `json:"fileName"`
	Size      int64     `json:"size"`
	MimeType  string    `json:"mimeType"`
	BotID     string    `json:"botId"`
	SessionID int64     `json:"sessionId"`
	RequestID string    `json:"requestId"`
	Source    string    `json:"sourcePath"`
	CreatedAt time.Time `json:"createdAt"`
}

// Artifact is a stable ID and a label for a group of Versions. Versions are in ascending order.
type Artifact struct {
	ProjectID  string
	ID         string
	Name       string
	LegacyName string
	Versions   []Version
}

// Latest returns the newest Version.
func (a Artifact) Latest() Version { return a.Versions[len(a.Versions)-1] }

// CreatedAt is the time of the first Version.
func (a Artifact) CreatedAt() time.Time { return a.Versions[0].CreatedAt }

// Published is the result of a publish. Body is the same bytes that the Version stores.
type Published struct {
	ID       string `json:"id"`
	Version  int    `json:"version"`
	Name     string `json:"name"`
	Size     int64  `json:"size"`
	URL      string `json:"url"`
	Body     []byte `json:"-"`
	FileName string `json:"-"`
}

// PublishArgs selects the workspace file and, optionally, the Artifact that gets the Version.
type PublishArgs struct {
	ProjectID  string
	Path       string
	ArtifactID string
}

// Filter narrows List to Artifacts that have a Version from the Bot or Session. A zero field does
// not filter. When SessionIDs is non-empty, it matches any Version whose SessionID is in the set
// and takes precedence over SessionID.
type Filter struct {
	ProjectID  string
	BotID      string
	SessionID  int64
	SessionIDs map[int64]bool
	Limit      int
}

type record struct {
	ProjectID  string `json:"projectId,omitempty"`
	Name       string `json:"name"`
	LegacyName string `json:"legacyName,omitempty"`
}

// WorkspaceReader reads up to maxBytes of a regular non-symlink file of the working directory of the
// calling session, in its execution environment.
type WorkspaceReader func(ctx context.Context, caller engine.TaskContext, relPath string, maxBytes int64) ([]byte, error)

type Service struct {
	Changes *change.Broker // Set before use.

	dataDir       string
	readWorkspace WorkspaceReader
	root          *os.Root   // <data dir>/artifacts. Start opens it.
	mu            sync.Mutex // Orders Version numbers and every change of the directory.
}

func New(dataDir string, readWorkspace WorkspaceReader) *Service {
	return &Service{dataDir: dataDir, readWorkspace: readWorkspace}
}

// VersionURL is the locator of one Version. It is not a credential.
func VersionURL(id string, version int) string {
	return "/api/artifacts/" + id + "/versions/" + strconv.Itoa(version)
}

// IsRawVersionPath identifies the fixed and legacy byte routes, not metadata or
// trusted preview pages. Pass URL.EscapedPath: ServeMux matches escaped paths
// one decoded segment at a time, including encoded literals.
func IsRawVersionPath(escapedPath string) bool {
	parts := strings.Split(escapedPath, "/")
	if len(parts) != 6 || parts[0] != "" || parts[3] == "" || parts[5] == "" {
		return false
	}
	for _, i := range [...]int{1, 2, 4} {
		decoded, err := url.PathUnescape(parts[i])
		if err != nil {
			return false
		}
		parts[i] = decoded
	}
	return parts[1] == "api" && (parts[2] == "artifacts" && parts[4] == "versions" ||
		parts[2] == "bots" && parts[4] == "artifacts")
}

// Only a UUID in its normal form names an Artifact.
func checkID(id string) error {
	if u, err := uuid.Parse(id); err != nil || u.String() != id {
		return fmt.Errorf("%w: %q is not an Artifact ID", ErrNotFound, id)
	}
	return nil
}

func checkName(name string) error {
	if strings.TrimSpace(name) == "" || name == "." || name == ".." || len(name) > 255 || strings.ContainsAny(name, "/\\") || strings.ContainsFunc(name, unicode.IsControl) {
		return fmt.Errorf("%w: use a file name of 1 to 255 bytes without paths or control characters", ErrInvalidName)
	}
	return nil
}

func readJSON(root *os.Root, name string, v any) error {
	data, err := root.ReadFile(name)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

func (s *Service) writeJSON(name string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.root.WriteFile(name, data, 0o600)
}

// openRegular opens a file for a read that never blocks, and accepts only a regular file.
func openRegular(root *os.Root, name string) (*os.File, error) {
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		_ = f.Close()
		return nil, errors.Join(err, ErrNotFound)
	}
	return f, nil
}

func mimeOf(name string, data []byte) string {
	if t := mime.TypeByExtension(strings.ToLower(filepath.Ext(name))); t != "" {
		return t
	}
	return http.DetectContentType(data)
}

func versionDir(id string, n int) string { return path.Join(id, strconv.Itoa(n)) }

// readVersion reads the metadata of one Version and nothing else of its Artifact.
func readVersion(root *os.Root, id string, n int) (Version, error) {
	var v Version
	if err := checkID(id); err != nil || n < 1 {
		return v, ErrNotFound
	}
	if err := readJSON(root, path.Join(versionDir(id, n), "meta.json"), &v); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			err = ErrNotFound
		}
		return v, err
	}
	v.Number = n
	return v, checkName(v.FileName)
}

// openVersion opens the bytes of one Version. The caller closes the file.
func openVersion(root *os.Root, id string, n int) (Version, *os.File, error) {
	v, err := readVersion(root, id, n)
	if err != nil {
		return v, nil, err
	}
	f, err := openRegular(root, path.Join(versionDir(id, n), "file", v.FileName))
	return v, f, err
}

// scan reads the Versions that match glob, grouped by Artifact ID, in ascending order. It keeps an
// Artifact when keep is nil or accepts one of its Versions. A damaged or unknown entry is ignored.
func (s *Service) scan(glob string, keep func(Version) bool) (map[string][]Version, error) {
	files, err := fs.Glob(s.root.FS(), glob)
	if err != nil {
		return nil, err
	}
	out, kept := map[string][]Version{}, map[string]bool{}
	for _, name := range files {
		id, num, _ := strings.Cut(path.Dir(name), "/")
		n, err := strconv.Atoi(num)
		if err != nil || strconv.Itoa(n) != num {
			continue
		}
		v, err := readVersion(s.root, id, n)
		if err != nil {
			continue
		}
		out[id] = append(out[id], v)
		kept[id] = kept[id] || keep == nil || keep(v)
	}
	for id, versions := range out {
		if !kept[id] {
			delete(out, id)
			continue
		}
		slices.SortFunc(versions, func(x, y Version) int { return x.Number - y.Number })
	}
	return out, nil
}

// List returns the Artifacts that match the filter, the most recently published first.
func (s *Service) List(f Filter) ([]Artifact, error) {
	groups, err := s.scan("*/*/meta.json", func(v Version) bool {
		if len(f.SessionIDs) > 0 {
			return f.SessionIDs[v.SessionID]
		}
		return (f.BotID == "" || v.BotID == f.BotID) && (f.SessionID == 0 || v.SessionID == f.SessionID)
	})
	if err != nil {
		return nil, err
	}
	out := make([]Artifact, 0, len(groups))
	for id, versions := range groups {
		out = append(out, Artifact{ID: id, Versions: versions})
	}
	slices.SortFunc(out, func(x, y Artifact) int {
		return cmp.Or(y.Latest().CreatedAt.Compare(x.Latest().CreatedAt), cmp.Compare(y.ID, x.ID))
	})
	kept := out[:0]
	for i := range out {
		var rec record
		// List does not take the mutex, so a Delete can remove an entry after the scan.
		err := readJSON(s.root, path.Join(out[i].ID, "artifact.json"), &rec)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if rec.Name == "" || (f.ProjectID != "" && f.ProjectID != cmp.Or(rec.ProjectID, "none")) {
			continue
		}
		out[i].Name = rec.Name
		out[i].ProjectID = rec.ProjectID
		kept = append(kept, out[i])
		if len(kept) == f.Limit {
			break
		}
	}
	return kept, nil
}

// Get returns one Artifact with all its Versions.
func (s *Service) Get(id string) (Artifact, error) {
	var rec record
	if err := checkID(id); err != nil {
		return Artifact{}, err
	}
	groups, err := s.scan(id+"/*/meta.json", nil)
	if err == nil {
		err = readJSON(s.root, path.Join(id, "artifact.json"), &rec)
	}
	if errors.Is(err, fs.ErrNotExist) || (err == nil && len(groups[id]) == 0) {
		return Artifact{}, ErrNotFound
	}
	return Artifact{ProjectID: rec.ProjectID, ID: id, Name: rec.Name, LegacyName: rec.LegacyName, Versions: groups[id]}, err
}

// Open opens the bytes of one Version. The caller closes the file.
func (s *Service) Open(id string, number int) (Version, *os.File, error) {
	return openVersion(s.root, id, number)
}

// LatestFromRequest returns the most recently published Version whose RequestID matches requestID.
// It returns ErrNotFound when no Version matches. Callers must invoke it outside any SQLite write transaction.
func (s *Service) LatestFromRequest(requestID string) (string, Version, error) {
	if requestID == "" {
		return "", Version{}, ErrNotFound
	}
	groups, err := s.scan("*/*/meta.json", func(v Version) bool {
		return v.RequestID == requestID
	})
	if err != nil {
		return "", Version{}, err
	}
	var bestID string
	var best Version
	for id, versions := range groups {
		for _, v := range versions {
			if v.RequestID != requestID {
				continue
			}
			if bestID == "" || cmp.Or(v.CreatedAt.Compare(best.CreatedAt), cmp.Compare(id, bestID), cmp.Compare(v.Number, best.Number)) > 0 {
				bestID, best = id, v
			}
		}
	}
	if bestID == "" {
		return "", Version{}, ErrNotFound
	}
	return bestID, best, nil
}

// OpenLegacy opens version 1 of the Artifact that came from the old flat file of the Bot with this
// name. It never follows a later Version. The Bot only keys the lookup, so it still works after deletion.
func (s *Service) OpenLegacy(botID, name string) (Version, *os.File, error) {
	index, err := s.legacyIndex()
	if err != nil {
		return Version{}, nil, err
	}
	id, ok := index[legacyKey{botID, name}]
	if !ok {
		return Version{}, nil, ErrNotFound
	}
	return s.Open(id, 1)
}

// ResolveLocalFile checks a Version before passing its path to a desktop service. It accepts no
// host path, and the os.Root refuses a path or symlink that leaves the store.
func ResolveLocalFile(dataDir, id string, number int) (string, error) {
	root, err := os.OpenRoot(filepath.Join(dataDir, dirName))
	if err != nil {
		return "", err
	}
	defer func() { _ = root.Close() }()
	v, f, err := openVersion(root, id, number)
	if err != nil {
		return "", err
	}
	_ = f.Close()
	return filepath.Abs(filepath.Join(root.Name(), versionDir(id, number), "file", v.FileName))
}
