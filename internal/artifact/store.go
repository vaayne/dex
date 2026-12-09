// Package artifact stores immutable Versions of the files that a Bot hands to its Owner.
//
// The directory <data dir>/agents/<bot>/artifacts is the only record. This package owns its
// layout, so no caller builds a path:
//
//	<artifact id>/artifact.json      name, createdAt, legacyName
//	<artifact id>/<n>/meta.json      the Version metadata
//	<artifact id>/<n>/file/<name>    the bytes
//
// Every change is staged in <bot>/.artifacts-staging and committed with one rename. List and
// lookup scan the meta.json files. If one Bot has tens of thousands of Versions and the scan is
// slow, add a read-only index. The directory stays the source of truth.
package artifact

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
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

	"github.com/recally-io/dex/internal/change"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/upload"
)

const (
	MaxSize     = 20 << 20
	dirName     = "artifacts"
	stagingName = ".artifacts-staging"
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
	SHA256    string    `json:"sha256"`
	MimeType  string    `json:"mimeType"`
	SessionID int64     `json:"sessionId"`
	RequestID string    `json:"requestId"`
	Source    string    `json:"sourcePath"`
	CreatedAt time.Time `json:"createdAt"`
}

// Artifact is a stable ID and a label for a group of Versions. Versions are in ascending order.
type Artifact struct {
	ID        string
	Name      string
	CreatedAt time.Time
	Versions  []Version
}

// Latest returns the newest Version.
func (a Artifact) Latest() Version { return a.Versions[len(a.Versions)-1] }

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
	Path       string
	ArtifactID string
	Name       string
}

// Filter narrows List. A zero field does not filter.
type Filter struct {
	SessionID int64
	Query     string
	Limit     int
}

type record struct {
	Name       string    `json:"name"`
	CreatedAt  time.Time `json:"createdAt"`
	LegacyName string    `json:"legacyName,omitempty"`
}

// WorkspaceReader reads up to maxBytes of a workspace-relative regular non-symlink file in the
// execution environment of the calling session.
type WorkspaceReader func(ctx context.Context, caller engine.TaskContext, relPath string, maxBytes int64) ([]byte, error)

type Service struct {
	Changes *change.Broker // Set before use.

	dataDir       string
	readWorkspace WorkspaceReader
	mu            sync.Mutex // Orders Version numbers and every change of the directory.
}

func New(dataDir string, readWorkspace WorkspaceReader) *Service {
	return &Service{dataDir: dataDir, readWorkspace: readWorkspace}
}

// VersionURL is the locator of one Version. It is not a credential.
func VersionURL(botID, id string, version int) string {
	return "/api/bots/" + url.PathEscape(botID) + "/artifacts/" + id + "/versions/" + strconv.Itoa(version)
}

// ParseRef reads an Artifact ID or a fixed Version URL. Only a bare ID has a zero Version.
func ParseRef(ref string) (botID, id string, version int, err error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", "", 0, fmt.Errorf("%w: pass an Artifact ID or a Version URL", ErrInvalidName)
	}
	if !strings.Contains(ref, "/") {
		return "", ref, 0, checkIDErr(ref)
	}
	u, err := url.Parse(ref)
	if err != nil {
		return "", "", 0, fmt.Errorf("%w: %w", ErrInvalidName, err)
	}
	parts := strings.Split(u.Path, "/")
	if len(parts) == 8 && parts[0] == "" && parts[1] == "api" && parts[2] == "bots" && parts[4] == "artifacts" && parts[6] == "versions" && checkName(parts[3]) == nil && checkIDErr(parts[5]) == nil {
		if n, err := strconv.Atoi(parts[7]); err == nil && n > 0 && strconv.Itoa(n) == parts[7] {
			return parts[3], parts[5], n, nil
		}
	}
	return "", "", 0, fmt.Errorf("%w: not an Artifact ID or Version URL", ErrInvalidName)
}

// Only a UUID in its normal form names an Artifact, so an ID cannot leave the directory.
func checkIDErr(id string) error {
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

func openDirectory(parent *os.Root, name string) (*os.Root, error) {
	before, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !before.IsDir() {
		return nil, errors.New("artifact directory must not be a symlink or file")
	}
	root, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	after, err := root.Stat(".")
	if err != nil || !os.SameFile(before, after) {
		_ = root.Close()
		if err != nil {
			return nil, err
		}
		return nil, errors.New("artifact directory changed while opening")
	}
	return root, nil
}

// openChain opens each name below base as a directory that is not a symlink. It does not close base.
func openChain(base *os.Root, names ...string) (*os.Root, error) {
	var cur *os.Root
	for _, name := range names {
		parent := base
		if cur != nil {
			parent = cur
		}
		next, err := openDirectory(parent, name)
		if cur != nil {
			_ = cur.Close()
		}
		if err != nil {
			return nil, err
		}
		cur = next
	}
	return cur, nil
}

// openFile opens a regular file that is not a symlink. The caller checks the name.
func openFile(root *os.Root, name string) (*os.File, error) {
	before, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, fs.ErrNotExist
	}
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	after, err := f.Stat()
	if err != nil || !after.Mode().IsRegular() || !os.SameFile(before, after) {
		_ = f.Close()
		if err != nil {
			return nil, err
		}
		return nil, fs.ErrNotExist
	}
	return f, nil
}

func readJSON(root *os.Root, name string, v any) error {
	f, err := openFile(root, name)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, 1<<20))
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

func writeFile(root *os.Root, name string, data []byte) error {
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, werr := f.Write(data)
	return errors.Join(werr, f.Close())
}

func writeJSON(root *os.Root, name string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return writeFile(root, name, data)
}

func (s *Service) botHome(botID string) string {
	return filepath.Join(s.dataDir, "agents", botID)
}

// home opens the Bot directory. The Bot's tools cannot write here, and the root refuses a path
// that leaves it.
func (s *Service) home(botID string) (*os.Root, error) {
	if err := checkName(botID); err != nil {
		return nil, err
	}
	base, err := os.OpenRoot(s.dataDir)
	if err != nil {
		return nil, err
	}
	defer base.Close()
	return openChain(base, "agents", botID)
}

// stage makes an empty staging directory and returns its path inside home.
func stage(home *os.Root) (string, error) {
	if err := home.MkdirAll(stagingName, 0700); err != nil {
		return "", err
	}
	scratch, err := openDirectory(home, stagingName)
	if err != nil {
		return "", err
	}
	defer scratch.Close()
	dir := path.Join(stagingName, uuid.NewV7().String())
	return dir, home.Mkdir(dir, 0700)
}

// commitVersion builds the Version off the visible tree. One rename publishes it.
func commitVersion(home *os.Root, id string, rec record, v Version, data io.Reader) (int64, error) {
	tmp, err := stage(home)
	if err != nil {
		return 0, err
	}
	defer func() { _ = home.RemoveAll(tmp) }()
	dir := tmp
	target := path.Join(dirName, id)
	if v.Number == 1 {
		dir = path.Join(tmp, "1")
		if err := writeJSON(home, path.Join(tmp, "artifact.json"), rec); err != nil {
			return 0, err
		}
	} else {
		target = path.Join(target, strconv.Itoa(v.Number))
	}
	if err := home.MkdirAll(path.Join(dir, "file"), 0700); err != nil {
		return 0, err
	}
	f, err := home.OpenFile(path.Join(dir, "file", v.FileName), os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return 0, err
	}
	hash := sha256.New()
	v.Size, err = io.Copy(io.MultiWriter(f, hash), data)
	var head [512]byte
	n, sniffErr := f.ReadAt(head[:], 0)
	if errors.Is(sniffErr, io.EOF) {
		sniffErr = nil
	}
	if err := errors.Join(err, sniffErr, f.Close()); err != nil {
		return 0, err
	}
	v.SHA256, v.MimeType = hex.EncodeToString(hash.Sum(nil)), mimeOf(v.FileName, head[:n])
	if err := writeJSON(home, path.Join(dir, "meta.json"), v); err != nil {
		return 0, err
	}
	return v.Size, home.Rename(tmp, target)
}

func mimeOf(name string, data []byte) string {
	if t := mime.TypeByExtension(strings.ToLower(filepath.Ext(name))); t != "" {
		return t
	}
	return http.DetectContentType(data)
}

// readArtifact loads one Artifact with all valid Versions. A directory that lacks a valid
// artifact.json or a Version file is not an Artifact or Version: the entry is ignored.
func readArtifact(artifacts *os.Root, id string) (Artifact, record, bool) {
	root, err := openDirectory(artifacts, id)
	if err != nil {
		return Artifact{}, record{}, false
	}
	defer func() { _ = root.Close() }()
	var rec record
	if readJSON(root, "artifact.json", &rec) != nil {
		return Artifact{}, record{}, false
	}
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return Artifact{}, record{}, false
	}
	a := Artifact{ID: id, Name: rec.Name, CreatedAt: rec.CreatedAt}
	for _, e := range entries {
		n, err := strconv.Atoi(e.Name())
		if err != nil || n < 1 || !e.IsDir() || strconv.Itoa(n) != e.Name() {
			continue
		}
		v, f, err := readVersion(root, n)
		if err != nil {
			continue
		}
		_ = f.Close()
		a.Versions = append(a.Versions, v)
	}
	slices.SortFunc(a.Versions, func(x, y Version) int { return x.Number - y.Number })
	return a, rec, len(a.Versions) > 0
}

func readVersion(root *os.Root, n int) (Version, *os.File, error) {
	if n < 1 {
		return Version{}, nil, ErrNotFound
	}
	version, err := openDirectory(root, strconv.Itoa(n))
	if err != nil {
		return Version{}, nil, err
	}
	defer version.Close()
	var v Version
	if err := readJSON(version, "meta.json", &v); err != nil {
		return v, nil, err
	}
	if err := checkName(v.FileName); err != nil {
		return v, nil, err
	}
	files, err := openDirectory(version, "file")
	if err != nil {
		return v, nil, err
	}
	defer files.Close()
	f, err := openFile(files, v.FileName)
	v.Number = n
	return v, f, err
}

// scan returns every Artifact of the Bot, newest Version first.
func (s *Service) scan(botID string) ([]Artifact, map[string]record, error) {
	home, err := s.home(botID)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = home.Close() }()
	artifacts, err := openDirectory(home, dirName)
	if os.IsNotExist(err) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = artifacts.Close() }()
	entries, err := fs.ReadDir(artifacts.FS(), ".")
	if err != nil {
		return nil, nil, err
	}
	var out []Artifact
	records := map[string]record{}
	for _, e := range entries {
		if !e.IsDir() || checkIDErr(e.Name()) != nil {
			continue
		}
		if a, rec, ok := readArtifact(artifacts, e.Name()); ok {
			out = append(out, a)
			records[a.ID] = rec
		}
	}
	slices.SortFunc(out, func(x, y Artifact) int {
		return cmp.Or(y.Latest().CreatedAt.Compare(x.Latest().CreatedAt), cmp.Compare(y.ID, x.ID))
	})
	return out, records, nil
}

// List returns the Bot's Artifacts, the most recently published first.
func (s *Service) List(botID string, f Filter) ([]Artifact, error) {
	all, _, err := s.scan(botID)
	if err != nil {
		return nil, err
	}
	query := strings.ToLower(strings.TrimSpace(f.Query))
	out := make([]Artifact, 0, len(all))
	for _, a := range all {
		if query != "" && !strings.Contains(strings.ToLower(a.Name), query) && !strings.Contains(strings.ToLower(a.Latest().FileName), query) {
			continue
		}
		if f.SessionID != 0 && !slices.ContainsFunc(a.Versions, func(v Version) bool { return v.SessionID == f.SessionID }) {
			continue
		}
		out = append(out, a)
		if f.Limit > 0 && len(out) == f.Limit {
			break
		}
	}
	return out, nil
}

// Get returns one Artifact with all its Versions.
func (s *Service) Get(botID, id string) (Artifact, error) {
	a, _, err := s.load(botID, id)
	return a, err
}

func (s *Service) load(botID, id string) (Artifact, record, error) {
	if err := checkIDErr(id); err != nil {
		return Artifact{}, record{}, err
	}
	home, err := s.home(botID)
	if err != nil {
		return Artifact{}, record{}, err
	}
	defer func() { _ = home.Close() }()
	artifacts, err := openDirectory(home, dirName)
	if os.IsNotExist(err) {
		return Artifact{}, record{}, ErrNotFound
	}
	if err != nil {
		return Artifact{}, record{}, err
	}
	defer func() { _ = artifacts.Close() }()
	a, rec, ok := readArtifact(artifacts, id)
	if !ok {
		return Artifact{}, record{}, ErrNotFound
	}
	return a, rec, nil
}

// Version returns one Version of an Artifact. Number 0 selects the latest.
func (s *Service) Version(botID, id string, number int) (Artifact, Version, error) {
	a, err := s.Get(botID, id)
	if err != nil {
		return a, Version{}, err
	}
	if number == 0 {
		return a, a.Latest(), nil
	}
	for _, v := range a.Versions {
		if v.Number == number {
			return a, v, nil
		}
	}
	return a, Version{}, ErrNotFound
}

// Open opens the bytes of one Version. Number 0 selects the latest. The caller closes the file.
func (s *Service) Open(botID, id string, number int) (Artifact, Version, *os.File, error) {
	a, v, err := s.Version(botID, id, number)
	if err != nil {
		return a, v, nil, err
	}
	home, err := s.home(botID)
	if err != nil {
		return a, v, nil, err
	}
	defer func() { _ = home.Close() }()
	root, err := openChain(home, dirName, id, strconv.Itoa(v.Number), "file")
	if err != nil {
		return a, v, nil, err
	}
	defer func() { _ = root.Close() }()
	f, err := openFile(root, v.FileName)
	return a, v, f, err
}

// OpenLegacy opens version 1 of the Artifact that came from the old flat file with this name.
// It never follows a later Version.
func (s *Service) OpenLegacy(botID, name string) (Artifact, Version, *os.File, error) {
	all, records, err := s.scan(botID)
	if err != nil {
		return Artifact{}, Version{}, nil, err
	}
	for _, a := range all {
		if records[a.ID].LegacyName == name && name != "" {
			return s.Open(botID, a.ID, 1)
		}
	}
	return Artifact{}, Version{}, nil, ErrNotFound
}

// ResolveLocalFile checks a Version before passing its path to a desktop service. It accepts no
// host path and refuses a symlink at each level.
func ResolveLocalFile(dataDir, botID, id string, number int) (string, error) {
	if err := errors.Join(checkName(botID), checkIDErr(id)); err != nil || number < 1 {
		return "", errors.Join(err, ErrNotFound)
	}
	base, err := os.OpenRoot(dataDir)
	if err != nil {
		return "", err
	}
	defer func() { _ = base.Close() }()
	versionRoot, err := openChain(base, "agents", botID, dirName, id, strconv.Itoa(number))
	if err != nil {
		return "", err
	}
	defer func() { _ = versionRoot.Close() }()
	var v Version
	if err := readJSON(versionRoot, "meta.json", &v); err != nil || checkName(v.FileName) != nil {
		return "", errors.Join(err, ErrNotFound)
	}
	fileRoot, err := openDirectory(versionRoot, "file")
	if err != nil {
		return "", err
	}
	defer func() { _ = fileRoot.Close() }()
	file, err := openFile(fileRoot, v.FileName)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	return filepath.Abs(filepath.Join(fileRoot.Name(), v.FileName))
}

type Attached struct {
	Upload  engine.Attachment
	Name    string
	Version int
}

// Attach copies a Version into the destination Bot's Uploads. If stage is set, the copy is only
// kept when its Runner can receive it.
func (s *Service) Attach(srcBot, id string, number int, dstBot string, stage func(engine.Attachment) error) (Attached, error) {
	a, v, f, err := s.Open(srcBot, id, number)
	if err != nil {
		return Attached{}, err
	}
	store := upload.New(s.botHome(dstBot))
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

// Rename changes the label of an Artifact. Earlier links stay valid because they use the ID.
func (s *Service) Rename(botID, id, name string) (Artifact, error) {
	if err := checkName(name); err != nil {
		return Artifact{}, err
	}
	if err := checkIDErr(id); err != nil {
		return Artifact{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	home, err := s.home(botID)
	if err != nil {
		return Artifact{}, err
	}
	defer func() { _ = home.Close() }()
	a, rec, err := s.load(botID, id)
	if err != nil {
		return a, err
	}
	rec.Name = name
	tmp, err := stage(home)
	if err != nil {
		return a, err
	}
	defer func() { _ = home.RemoveAll(tmp) }()
	if err := writeJSON(home, path.Join(tmp, "artifact.json"), rec); err != nil {
		return a, err
	}
	if err := home.Rename(path.Join(tmp, "artifact.json"), path.Join(dirName, id, "artifact.json")); err != nil {
		return a, err
	}
	s.Changes.Publish(change.TopicArtifacts)
	a.Name = name
	return a, nil
}

// Delete removes an Artifact with all its Versions. It moves the directory to staging first, so
// a stop during the removal leaves no partial entry in the list.
func (s *Service) Delete(botID, id string) error {
	if err := checkIDErr(id); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	home, err := s.home(botID)
	if err != nil {
		return err
	}
	defer func() { _ = home.Close() }()
	if _, err := s.Get(botID, id); err != nil {
		return err
	}
	tmp, err := stage(home)
	if err != nil {
		return err
	}
	defer func() { _ = home.RemoveAll(tmp) }()
	if err := home.Rename(path.Join(dirName, id), path.Join(tmp, id)); err != nil {
		return err
	}
	s.Changes.Publish(change.TopicArtifacts)
	return nil
}

// Publish stores the workspace file as a new Version. The Version goes to the Artifact in
// args.ArtifactID, else to the Artifact that this Session published from the same path before,
// else to a new Artifact named args.Name or the file name. Each publish makes a Version, also
// when the bytes did not change. The Name of an existing Artifact does not change.
func (s *Service) Publish(ctx context.Context, caller engine.TaskContext, sessionID int64, args PublishArgs) (Published, error) {
	if !filepath.IsLocal(args.Path) || args.Path == "." {
		return Published{}, fmt.Errorf("%w: use a workspace-relative file path", ErrInvalidName)
	}
	sourcePath := filepath.ToSlash(filepath.Clean(args.Path))
	fileName := filepath.Base(args.Path)
	name := args.Name
	if name == "" {
		name = fileName
	}
	if err := errors.Join(checkName(fileName), checkName(name)); err != nil {
		return Published{}, err
	}
	if args.ArtifactID != "" {
		if err := checkIDErr(args.ArtifactID); err != nil {
			return Published{}, err
		}
	}
	if s.readWorkspace == nil {
		return Published{}, errors.New("workspace reader is not configured")
	}
	data, err := s.readWorkspace(ctx, caller, args.Path, MaxSize)
	if err != nil {
		return Published{}, err
	}
	if len(data) > MaxSize {
		return Published{}, errors.New("publish a regular file of at most 20 MiB")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	home, err := s.home(caller.BotID)
	if err != nil {
		return Published{}, err
	}
	defer home.Close()
	id := args.ArtifactID
	if id == "" {
		id, err = s.sameSessionArtifact(caller.BotID, sessionID, sourcePath)
		if err != nil {
			return Published{}, err
		}
	}
	now, n := time.Now().UTC(), 1
	if id != "" {
		existing, err := s.Get(caller.BotID, id)
		if err != nil {
			return Published{}, err
		}
		n, name = existing.Latest().Number+1, existing.Name
	} else {
		id = uuid.NewV7().String()
		if err := home.Mkdir(dirName, 0700); err != nil && !os.IsExist(err) {
			return Published{}, err
		}
	}
	v := Version{Number: n, FileName: fileName, SessionID: sessionID, RequestID: caller.SourceRequestID, Source: sourcePath, CreatedAt: now}
	size, err := commitVersion(home, id, record{Name: name, CreatedAt: now}, v, bytes.NewReader(data))
	if err != nil {
		return Published{}, err
	}
	s.Changes.Publish(change.TopicArtifacts)
	return Published{ID: id, Version: n, Name: name, Size: size, URL: VersionURL(caller.BotID, id, n), Body: data, FileName: fileName}, nil
}

// sameSessionArtifact finds the most recent publish from this Session and path.
func (s *Service) sameSessionArtifact(botID string, sessionID int64, sourcePath string) (string, error) {
	all, _, err := s.scan(botID)
	var id string
	var latest time.Time
	for _, a := range all {
		for _, v := range a.Versions {
			if v.SessionID == sessionID && v.Source == sourcePath && (id == "" || v.CreatedAt.After(latest)) {
				id, latest = a.ID, v.CreatedAt
			}
		}
	}
	return id, err
}

// Start removes the staging directory of every Bot and upgrades old flat files into Artifacts.
// A stop at any step leaves every file in the old place or in a complete Artifact.
func (s *Service) Start() error {
	entries, err := os.ReadDir(filepath.Join(s.dataDir, "agents"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range entries {
		if e.IsDir() {
			if err := s.upgrade(e.Name()); err != nil {
				errs = append(errs, fmt.Errorf("artifacts of bot %q: %w", e.Name(), err))
			}
		}
	}
	return errors.Join(errs...)
}

func (s *Service) upgrade(botID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	home, err := s.home(botID)
	if err != nil {
		return err
	}
	defer func() { _ = home.Close() }()
	if err := home.RemoveAll(stagingName); err != nil {
		return err
	}
	artifacts, err := openDirectory(home, dirName)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = artifacts.Close() }()
	entries, err := fs.ReadDir(artifacts.FS(), ".")
	if err != nil {
		return err
	}
	var flat []string
	for _, e := range entries {
		if e.Type().IsRegular() && checkName(e.Name()) == nil {
			flat = append(flat, e.Name())
		}
	}
	if len(flat) == 0 {
		return nil
	}
	all, records, err := s.scan(botID)
	if err != nil {
		return err
	}
	upgraded := map[string]bool{}
	for _, a := range all {
		if a.Versions[0].Number == 1 {
			upgraded[records[a.ID].LegacyName] = true
		}
	}
	for _, name := range flat {
		if !upgraded[name] {
			if err := s.upgradeFile(home, artifacts, name); err != nil {
				return err
			}
		}
		// The Artifact is committed, so the old file is a copy.
		if err := artifacts.Remove(name); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) upgradeFile(home, artifacts *os.Root, name string) error {
	f, err := openFile(artifacts, name)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	stat, err := f.Stat()
	if err != nil {
		return err
	}
	created := stat.ModTime().UTC()
	v := Version{Number: 1, FileName: name, CreatedAt: created}
	_, err = commitVersion(home, uuid.NewV7().String(), record{Name: name, CreatedAt: created, LegacyName: name}, v, f)
	return err
}
