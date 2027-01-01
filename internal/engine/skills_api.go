package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"

	"github.com/vaayne/dex/internal/runner"
)

// ErrSkillExists means a skill with that directory or declared name already exists at this scope.
var ErrSkillExists = errors.New("a skill with this name already exists at this level")

const maxSkillFileBytes = 256 * 1024

var skillDirNamePattern = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9_.-]{0,63}$`)

// SkillDetail describes one skill, its files, and the contents of one UTF-8 file inside it.
type SkillDetail struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Scope       string   `json:"scope"`
	DirName     string   `json:"dirName"`
	Path        string   `json:"path"`
	Overrides   bool     `json:"overrides"`
	HasShared   bool     `json:"hasShared"`
	Editable    bool     `json:"editable"`
	Error       string   `json:"error,omitempty"`
	Files       []string `json:"files"`
	ActiveFile  string   `json:"activeFile"`
	Content     string   `json:"content"`
	Truncated   bool     `json:"truncated"`
}

type locatedSkill struct {
	info    SkillInfo
	dirRel  string
	dirName string
	base    string
	files   []string
}

func (a *Bots) sharedSkillLevel() ExtensionLevel {
	return ExtensionLevel{Scope: "dex", Dir: canonicalExtensionPath(filepath.Join(a.config.DataDir, ".agents"))}
}

func (a *Bots) botSkillLevel(botID string) ExtensionLevel {
	botDir := filepath.Join(a.config.DataDir, "agents", botID)
	return ExtensionLevel{Scope: "agent", Dir: canonicalExtensionPath(filepath.Join(botDir, ".agents"))}
}

func (a *Bots) locateManagedSkill(level ExtensionLevel, name string) (locatedSkill, bool, error) {
	store := a.skillStore(level)
	snapshots, err := scanSkillSnapshots([]ExtensionLevel{level}, map[string]*skillStore{level.Scope: store})
	if err != nil {
		return locatedSkill{}, false, err
	}
	snapshot := snapshots[level.Scope]
	base := filepath.Join(level.Dir, "skills")
	allFiles := snapshot.Files()
	dirs, names := map[string]bool{}, map[string]bool{}
	for _, rel := range allFiles {
		if path.Base(rel) != "SKILL.md" {
			continue
		}
		dir := path.Dir(rel)
		skip := false
		for parent := dir; parent != "."; parent = path.Dir(parent) {
			if dirs[parent] || strings.HasPrefix(path.Base(parent), ".") || path.Base(parent) == "node_modules" {
				skip = true
				break
			}
		}
		if skip {
			continue
		}
		dirs[dir] = true
		data, readErr := snapshot.Read(rel)
		parsedName, desc, warning := parseSkill(string(data), path.Base(dir))
		if readErr != nil {
			warning = "cannot read SKILL.md"
		}
		if names[parsedName] {
			continue
		}
		names[parsedName] = true
		if parsedName != name {
			continue
		}
		prefix := dir + "/"
		files := []string{}
		for _, candidate := range allFiles {
			if relInSkill, ok := strings.CutPrefix(candidate, prefix); ok && validSkillRel(candidate) {
				files = append(files, relInSkill)
			}
		}
		slices.Sort(files)
		return locatedSkill{
			info: SkillInfo{
				Name:        parsedName,
				Description: desc,
				Scope:       level.Scope,
				Path:        filepath.Join(base, filepath.FromSlash(rel)),
				Error:       warning,
			},
			dirRel:  dir,
			dirName: path.Base(dir),
			base:    base,
			files:   files,
		}, true, nil
	}
	return locatedSkill{}, false, nil
}

func readSkillFileText(base, dirRel, requested string, files []string) (activeFile, content string, truncated bool, err error) {
	activeFile = cmp.Or(strings.TrimSpace(requested), "SKILL.md")
	if !validSkillRel(activeFile) || strings.HasPrefix(activeFile, "/") || strings.Contains(activeFile, "\\") {
		return "", "", false, fmt.Errorf("%w: invalid skill file path", ErrInvalidInput)
	}
	fullRel := path.Join(dirRel, activeFile)
	if !validSkillRel(fullRel) {
		return "", "", false, fmt.Errorf("%w: invalid skill file path", ErrInvalidInput)
	}
	if !slices.Contains(files, activeFile) {
		return "", "", false, fmt.Errorf("skill file not found: %w", os.ErrNotExist)
	}
	skillWrites.Lock()
	defer skillWrites.Unlock()
	if _, err := confineRegularFile(base, fullRel, "skills", false); err != nil {
		return "", "", false, fmt.Errorf("skill file not found: %w", os.ErrNotExist)
	}
	data, err := os.ReadFile(filepath.Join(base, filepath.FromSlash(fullRel))) //nolint:gosec // Confined inside the managed skill store.
	if err != nil {
		return "", "", false, err
	}
	if len(data) > maxSkillFileBytes {
		data = data[:maxSkillFileBytes]
		truncated = true
		for len(data) > 0 && !utf8.Valid(data) {
			data = data[:len(data)-1]
		}
	}
	if !utf8.Valid(data) {
		return "", "", false, fmt.Errorf("%w: file is not UTF-8 text", ErrInvalidInput)
	}
	return activeFile, string(data), truncated, nil
}

func openAndCommitSkillStore(ctx context.Context, store *skillStore) error {
	if info, err := os.Lstat(store.repo.Dir); err == nil && !info.IsDir() {
		return fmt.Errorf("skill store %s must be a directory, not a symlink", store.repo.Dir)
	}
	if err := store.repo.Open(ctx); err != nil {
		return err
	}
	_, err := store.repo.Commit(ctx, "Update skills from web")
	return err
}

func (a *Bots) GetSharedSkill(ctx context.Context, name, file string) (SkillDetail, error) {
	if ctx.Err() != nil {
		return SkillDetail{}, context.Cause(ctx)
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return SkillDetail{}, ErrInvalidInput
	}
	found, ok, err := a.locateManagedSkill(a.sharedSkillLevel(), name)
	if err != nil {
		return SkillDetail{}, err
	}
	if !ok {
		return SkillDetail{}, fmt.Errorf("skill not found: %w", os.ErrNotExist)
	}
	active, content, truncated, err := readSkillFileText(found.base, found.dirRel, file, found.files)
	if err != nil {
		return SkillDetail{}, err
	}
	return SkillDetail{
		Name:        found.info.Name,
		Description: found.info.Description,
		Scope:       "dex",
		DirName:     found.dirName,
		Path:        found.info.Path,
		Overrides:   false,
		HasShared:   true,
		Editable:    true,
		Error:       found.info.Error,
		Files:       found.files,
		ActiveFile:  active,
		Content:     content,
		Truncated:   truncated,
	}, nil
}

func (a *Bots) CreateSharedSkill(ctx context.Context, dirName, content string) (SkillDetail, error) {
	name, err := a.createManagedSkill(ctx, a.sharedSkillLevel(), dirName, content)
	if err != nil {
		return SkillDetail{}, err
	}
	a.markExtensionChange("", "dex", "skill create")
	return a.GetSharedSkill(ctx, name, "SKILL.md")
}

func (a *Bots) UpdateSharedSkill(ctx context.Context, name, content string) (SkillDetail, error) {
	updatedName, err := a.updateManagedSkill(ctx, a.sharedSkillLevel(), name, content)
	if err != nil {
		return SkillDetail{}, err
	}
	a.markExtensionChange("", "dex", "skill update")
	return a.GetSharedSkill(ctx, updatedName, "SKILL.md")
}

func (a *Bots) DeleteSharedSkill(ctx context.Context, name string) error {
	if err := a.deleteManagedSkill(ctx, a.sharedSkillLevel(), name); err != nil {
		return err
	}
	a.markExtensionChange("", "dex", "skill delete")
	return nil
}

func (a *Bots) GetBotSkill(ctx context.Context, botID, name, scopeFilter, file string) (SkillDetail, error) {
	if !botIDPattern.MatchString(botID) {
		return SkillDetail{}, ErrInvalidInput
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return SkillDetail{}, ErrInvalidInput
	}
	if scopeFilter != "" && scopeFilter != "dex" && scopeFilter != "agent" && scopeFilter != "workdir" {
		return SkillDetail{}, ErrInvalidInput
	}
	sharedLevel := a.sharedSkillLevel()
	botLevel := a.botSkillLevel(botID)
	sharedLoc, hasShared, err := a.locateManagedSkill(sharedLevel, name)
	if err != nil {
		return SkillDetail{}, err
	}
	botLoc, hasBot, err := a.locateManagedSkill(botLevel, name)
	if err != nil {
		return SkillDetail{}, err
	}
	if scopeFilter == "dex" {
		if !hasShared {
			return SkillDetail{}, fmt.Errorf("skill not found: %w", os.ErrNotExist)
		}
		active, content, truncated, err := readSkillFileText(sharedLoc.base, sharedLoc.dirRel, file, sharedLoc.files)
		if err != nil {
			return SkillDetail{}, err
		}
		return SkillDetail{
			Name:        sharedLoc.info.Name,
			Description: sharedLoc.info.Description,
			Scope:       "dex",
			DirName:     sharedLoc.dirName,
			Path:        sharedLoc.info.Path,
			Overrides:   false,
			HasShared:   true,
			Editable:    false,
			Error:       sharedLoc.info.Error,
			Files:       sharedLoc.files,
			ActiveFile:  active,
			Content:     content,
			Truncated:   truncated,
		}, nil
	}
	if scopeFilter == "agent" {
		if !hasBot {
			return SkillDetail{}, fmt.Errorf("skill not found: %w", os.ErrNotExist)
		}
		active, content, truncated, err := readSkillFileText(botLoc.base, botLoc.dirRel, file, botLoc.files)
		if err != nil {
			return SkillDetail{}, err
		}
		return SkillDetail{
			Name:        botLoc.info.Name,
			Description: botLoc.info.Description,
			Scope:       "agent",
			DirName:     botLoc.dirName,
			Path:        botLoc.info.Path,
			Overrides:   hasShared,
			HasShared:   hasShared,
			Editable:    true,
			Error:       botLoc.info.Error,
			Files:       botLoc.files,
			ActiveFile:  active,
			Content:     content,
			Truncated:   truncated,
		}, nil
	}
	// Resolve the effective winning skill for this Bot (workdir > agent > dex).
	if scopeFilter == "" || scopeFilter == "workdir" {
		if detail, found, workdirErr := a.getWorkdirSkill(ctx, botID, name, hasShared || hasBot, hasShared, file); workdirErr != nil {
			return SkillDetail{}, workdirErr
		} else if found {
			return detail, nil
		}
		if scopeFilter == "workdir" {
			return SkillDetail{}, fmt.Errorf("skill not found: %w", os.ErrNotExist)
		}
	}
	if hasBot {
		active, content, truncated, err := readSkillFileText(botLoc.base, botLoc.dirRel, file, botLoc.files)
		if err != nil {
			return SkillDetail{}, err
		}
		return SkillDetail{
			Name:        botLoc.info.Name,
			Description: botLoc.info.Description,
			Scope:       "agent",
			DirName:     botLoc.dirName,
			Path:        botLoc.info.Path,
			Overrides:   hasShared,
			HasShared:   hasShared,
			Editable:    true,
			Error:       botLoc.info.Error,
			Files:       botLoc.files,
			ActiveFile:  active,
			Content:     content,
			Truncated:   truncated,
		}, nil
	}
	if hasShared {
		active, content, truncated, err := readSkillFileText(sharedLoc.base, sharedLoc.dirRel, file, sharedLoc.files)
		if err != nil {
			return SkillDetail{}, err
		}
		return SkillDetail{
			Name:        sharedLoc.info.Name,
			Description: sharedLoc.info.Description,
			Scope:       "dex",
			DirName:     sharedLoc.dirName,
			Path:        sharedLoc.info.Path,
			Overrides:   false,
			HasShared:   true,
			Editable:    false,
			Error:       sharedLoc.info.Error,
			Files:       sharedLoc.files,
			ActiveFile:  active,
			Content:     content,
			Truncated:   truncated,
		}, nil
	}
	return SkillDetail{}, fmt.Errorf("skill not found: %w", os.ErrNotExist)
}

func (a *Bots) getWorkdirSkill(ctx context.Context, botID, name string, overrides, hasShared bool, file string) (SkillDetail, bool, error) {
	active := cmp.Or(strings.TrimSpace(file), "SKILL.md")
	if active != "SKILL.md" {
		return SkillDetail{}, false, nil
	}
	info, err := a.Extensions(ctx, botID)
	if err != nil {
		return SkillDetail{}, false, err
	}
	var target *SkillInfo
	for i := range info.Skills {
		if info.Skills[i].Name == name && info.Skills[i].Scope == "workdir" {
			target = &info.Skills[i]
			break
		}
	}
	if target == nil {
		return SkillDetail{}, false, nil
	}
	var content string
	err = a.withRunner(ctx, botID, "", func(h runner.Handle) error {
		if h.Kind() == runner.KindLocal {
			data, readErr := os.ReadFile(target.Path) //nolint:gosec // Discovered workdir SKILL.md under the Bot workspace.
			if readErr != nil {
				return readErr
			}
			content = string(data)
			return nil
		}
		env, envErr := h.Env(ctx, h.Workspace(), nil)
		if envErr != nil {
			return envErr
		}
		text, readErr := env.ReadTextFile(ctx, target.Path)
		if readErr != nil {
			return readErr
		}
		content = text
		return nil
	})
	if err != nil {
		return SkillDetail{}, false, err
	}
	truncated := false
	if len(content) > maxSkillFileBytes {
		b := []byte(content[:maxSkillFileBytes])
		for len(b) > 0 && !utf8.Valid(b) {
			b = b[:len(b)-1]
		}
		content = string(b)
		truncated = true
	}
	return SkillDetail{
		Name:        target.Name,
		Description: target.Description,
		Scope:       "workdir",
		DirName:     path.Base(path.Dir(filepath.ToSlash(target.Path))),
		Path:        target.Path,
		Overrides:   overrides,
		HasShared:   hasShared,
		Editable:    false,
		Error:       target.Error,
		Files:       []string{"SKILL.md"},
		ActiveFile:  "SKILL.md",
		Content:     content,
		Truncated:   truncated,
	}, true, nil
}

func (a *Bots) CreateBotSkill(ctx context.Context, botID, dirName, content string) (SkillDetail, error) {
	if err := db.CheckBotWrite(ctx, sqlc.New(a.control), botID); err != nil {
		return SkillDetail{}, err
	}
	if !botIDPattern.MatchString(botID) {
		return SkillDetail{}, ErrInvalidInput
	}
	name, err := a.createManagedSkill(ctx, a.botSkillLevel(botID), dirName, content)
	if err != nil {
		return SkillDetail{}, err
	}
	a.markExtensionChange(botID, "agent", "skill create")
	return a.GetBotSkill(ctx, botID, name, "agent", "SKILL.md")
}

func (a *Bots) UpdateBotSkill(ctx context.Context, botID, name, content string) (SkillDetail, error) {
	if err := db.CheckBotWrite(ctx, sqlc.New(a.control), botID); err != nil {
		return SkillDetail{}, err
	}
	if !botIDPattern.MatchString(botID) {
		return SkillDetail{}, ErrInvalidInput
	}
	updatedName, err := a.updateManagedSkill(ctx, a.botSkillLevel(botID), name, content)
	if err != nil {
		return SkillDetail{}, err
	}
	a.markExtensionChange(botID, "agent", "skill update")
	return a.GetBotSkill(ctx, botID, updatedName, "agent", "SKILL.md")
}

func (a *Bots) DeleteBotSkill(ctx context.Context, botID, name string) error {
	if err := db.CheckBotWrite(ctx, sqlc.New(a.control), botID); err != nil {
		return err
	}
	if !botIDPattern.MatchString(botID) {
		return ErrInvalidInput
	}
	if err := a.deleteManagedSkill(ctx, a.botSkillLevel(botID), name); err != nil {
		return err
	}
	a.markExtensionChange(botID, "agent", "skill delete")
	return nil
}

func (a *Bots) createManagedSkill(ctx context.Context, level ExtensionLevel, dirName, content string) (string, error) {
	dirName = strings.TrimSpace(dirName)
	if !skillDirNamePattern.MatchString(dirName) || !validSkillRel(dirName+"/SKILL.md") {
		return "", fmt.Errorf("%w: skill directory name must use letters, digits, hyphens, underscores, or dots", ErrInvalidInput)
	}
	if len(content) == 0 || len(content) > maxSkillFileBytes || !utf8.ValidString(content) {
		return "", fmt.Errorf("%w: SKILL.md must be non-empty UTF-8 text up to 256 KiB", ErrInvalidInput)
	}
	parsedName, _, parseErr := parseSkill(content, dirName)
	if parseErr != "" {
		return "", fmt.Errorf("%w: %s", ErrInvalidInput, parseErr)
	}
	if _, exists, err := a.locateManagedSkill(level, parsedName); err != nil {
		return "", err
	} else if exists {
		return "", ErrSkillExists
	}
	store := a.skillStore(level)
	base := filepath.Join(level.Dir, "skills")
	err := func() error {
		skillWrites.Lock()
		defer skillWrites.Unlock()
		if err := os.MkdirAll(base, 0o700); err != nil {
			return err
		}
		dest := filepath.Join(base, dirName)
		if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
			if err != nil {
				return err
			}
			return ErrSkillExists
		}
		if err := os.MkdirAll(dest, 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dest, "SKILL.md"), []byte(content), 0o600); err != nil {
			_ = os.RemoveAll(dest)
			return err
		}
		return openAndCommitSkillStore(ctx, store)
	}()
	if err != nil {
		return "", err
	}
	return parsedName, nil
}

func (a *Bots) updateManagedSkill(ctx context.Context, level ExtensionLevel, name, content string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", ErrInvalidInput
	}
	if len(content) == 0 || len(content) > maxSkillFileBytes || !utf8.ValidString(content) {
		return "", fmt.Errorf("%w: SKILL.md must be non-empty UTF-8 text up to 256 KiB", ErrInvalidInput)
	}
	found, ok, err := a.locateManagedSkill(level, name)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("skill not found: %w", os.ErrNotExist)
	}
	parsedName, _, parseErr := parseSkill(content, found.dirName)
	if parseErr != "" {
		return "", fmt.Errorf("%w: %s", ErrInvalidInput, parseErr)
	}
	if parsedName != name {
		if _, collision, err := a.locateManagedSkill(level, parsedName); err != nil {
			return "", err
		} else if collision {
			return "", ErrSkillExists
		}
	}
	store := a.skillStore(level)
	rel := path.Join(found.dirRel, "SKILL.md")
	err = func() error {
		skillWrites.Lock()
		defer skillWrites.Unlock()
		if _, err := confineRegularFile(found.base, rel, "skills", true); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(found.base, filepath.FromSlash(rel)), []byte(content), 0o600); err != nil {
			return err
		}
		return openAndCommitSkillStore(ctx, store)
	}()
	if err != nil {
		return "", err
	}
	return parsedName, nil
}

func (a *Bots) deleteManagedSkill(ctx context.Context, level ExtensionLevel, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return ErrInvalidInput
	}
	found, ok, err := a.locateManagedSkill(level, name)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("skill not found: %w", os.ErrNotExist)
	}
	if found.dirRel == "" || found.dirRel == "." || !validSkillRel(found.dirRel) {
		return ErrInvalidInput
	}
	store := a.skillStore(level)
	return func() error {
		skillWrites.Lock()
		defer skillWrites.Unlock()
		target := filepath.Join(found.base, filepath.FromSlash(found.dirRel))
		if err := os.RemoveAll(target); err != nil {
			return err
		}
		warningPath := filepath.Join(level.Dir, ".skill-import-warnings", found.dirName)
		if err := os.Remove(warningPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return openAndCommitSkillStore(ctx, store)
	}()
}
