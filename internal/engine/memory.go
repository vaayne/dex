package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf16"

	"github.com/vaayne/dex/harness/durable"
	durableenv "github.com/vaayne/dex/harness/env"
	envnode "github.com/vaayne/dex/harness/env/node"
	"github.com/vaayne/dex/harness/tools"
	"github.com/vaayne/dex/internal/privatepath"
	"github.com/vaayne/dex/internal/prompts"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/vault"
)

type memoryRepo struct {
	lookup      func(context.Context, Ref) (MemoryContext, error)
	Dir         string
	environment []string
	mu          sync.Mutex
	ready       bool
	noGit       bool
	kind        string
}

func newMemoryRepo(path string, environment map[string]string) *memoryRepo {
	m := &memoryRepo{Dir: path, kind: "memory", environment: []string{}}
	for key, value := range environment {
		if !strings.HasPrefix(key, "GIT_") {
			m.environment = append(m.environment, key+"="+value)
		}
	}
	return m
}

func (m *memoryRepo) Open(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ready {
		return nil
	}
	if err := os.MkdirAll(m.Dir, 0700); err != nil {
		return err
	}
	if m.kind == "memory" {
		f, err := os.OpenFile(filepath.Join(m.Dir, "MEMORY.md"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err == nil {
			_, err = f.WriteString("# Memory\n\n## Index\n")
			err = errors.Join(err, f.Close())
		}
		if err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
	}
	if _, err := exec.LookPath("git"); errors.Is(err, exec.ErrNotFound) {
		m.noGit = true
		m.ready = true
		return nil
	}
	root, err := m.git(ctx, "rev-parse", "--show-toplevel")
	canonical, e := filepath.EvalSymlinks(m.Dir)
	if e != nil {
		return e
	}
	message := "Recover uncommitted " + m.kind + " changes"
	if err != nil || strings.TrimSpace(root) != canonical {
		if _, err = m.git(ctx, "init", "--quiet"); err != nil {
			return err
		}
		if m.kind == "memory" {
			message = "Create memory repo"
		}
	}
	if _, err = m.commit(ctx, message); err != nil {
		return err
	}
	m.ready = true
	return nil
}

func (m *memoryRepo) git(ctx context.Context, args ...string) (string, error) {
	operation := args[0]
	// Bot files must not run Git hooks or monitors with the dex process environment.
	args = append([]string{"-c", "core.hooksPath=" + os.DevNull, "-c", "core.fsmonitor=false"}, args...)
	cmd := exec.CommandContext(ctx, "git", args...) //nolint:gosec // Arguments are fixed git operations; commit messages follow -m.
	cmd.Dir = m.Dir
	cmd.Env = m.environment
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("%s git %s: %w", m.kind, operation, err)
	}
	return string(out), nil
}

func (m *memoryRepo) Commit(ctx context.Context, message string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.commit(ctx, message)
}

func (m *memoryRepo) commit(ctx context.Context, message string) (bool, error) {
	if m.noGit {
		return false, nil
	}
	status, err := m.git(ctx, "status", "--porcelain")
	if err != nil || strings.TrimSpace(status) == "" {
		return false, err
	}
	if _, err = m.git(ctx, "add", "--all"); err != nil {
		return false, err
	}
	_, err = m.git(ctx, "-c", "user.name=dex", "-c", "user.email=dex@localhost", "commit", "--quiet", "-m", message)
	return err == nil, err
}

const (
	memorySearchDefault = 50
	memorySearchMax     = 200
)

func (m *memoryRepo) Extension(botID string, cliTools CLITools, secrets vault.Snapshot) *Extension {
	index := func(key, rel string) *durable.PromptSection {
		return cliTools.ExposeSection(&durable.PromptSection{Key: key, Render: func(ctx context.Context, input durable.PromptInput) (*string, error) {
			access, err := m.access(ctx, botID, int64(input.ConversationID))
			if err != nil {
				return nil, err
			}
			if access.ProjectID != "" {
				if key == "memory" {
					return m.projectSummaries(botID, secrets), nil
				}
				if access.PrivateOwner != "" {
					return m.loadIndex(access.PrivateOwner, "agents/"+access.PrivateOwner+"/MEMORY.md", secrets, true)
				}
				return m.loadIndex("project-"+access.ProjectID, "MEMORY.md", secrets, true)
			}
			_, cli := CLIWorkdirForTool(ctx)
			return m.loadIndex(botID, rel, secrets, cli)
		}})
	}
	return &Extension{
		Name: "memory",
		Sections: []*durable.PromptSection{
			index("memory", "MEMORY.md"),
			index("agent-memory", path.Join("agents", botID, "MEMORY.md")),
		},
		Tools: m.tools(botID, cliTools, secrets),
	}
}

func (m *memoryRepo) memoryContextExtension(botID string, cliTools CLITools, source func(context.Context, durable.ConversationID) (string, error)) *Extension {
	return &Extension{
		Name: "memory-context",
		Sections: []*durable.PromptSection{
			cliTools.ExposeSection(&durable.PromptSection{Key: "memory-rules", Render: func(ctx context.Context, input durable.PromptInput) (*string, error) {
				rules := "Bot ID: " + botID + "."
				access, err := m.access(ctx, botID, int64(input.ConversationID))
				if err != nil {
					return nil, err
				}
				if access.ProjectID != "" {
					rules += "\n" + prompts.ProjectMemoryRole() + "\n"
				}
				if source != nil {
					from, err := source(ctx, input.ConversationID)
					if err != nil {
						return nil, err
					}
					if from != "" && !strings.HasPrefix(from, "dex:"+botID+"/dream/") {
						rules += " Memory provenance source for this chat: " + from + "."
					}
				}
				return new(rules), nil
			}}),
		},
	}
}

func (m *memoryRepo) loadIndex(botID, rel string, secrets vault.Snapshot, bounded bool) (*string, error) {
	rel, err := m.confineFile(botID, rel, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(m.Dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	data, err := root.ReadFile(filepath.FromSlash(rel))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	text := string(data)
	if secrets.HasMask() {
		text = maskJSONOrText(text, secrets.Mask)
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, nil
	}
	text = strings.ToValidUTF8(text, "\uFFFD")
	if !bounded {
		units := utf16.Encode([]rune(text))
		if len(units) > 16000 {
			text = string(utf16.Decode(units[:16000])) + fmt.Sprintf("\n\n[MEMORY.md has %d characters. Only the first 16000 are shown. Move entries to topic files.]", len(units))
		}
		return new(text), nil
	}
	const limit = 4 << 10
	const notice = "\n\n[Truncated to 4 KiB for CLI; use memory_read for full file.]"
	if len(text) > limit {
		text = cliPrefix(text, limit-len(notice)) + notice
	}
	return new(text), nil
}

type memoryToolAPI struct {
	durable.ToolExecutionAPI
	env durableenv.ExecutionEnv
}

func (a memoryToolAPI) Env() durableenv.ExecutionEnv { return a.env }

func (m *memoryRepo) tools(botID string, cliTools CLITools, secrets vault.Snapshot) []*durable.ToolRegistration {
	type searchArgs struct {
		Scope         *string `json:"scope"`
		Query         string  `json:"query"`
		Path          string  `json:"path"`
		CaseSensitive bool    `json:"caseSensitive"`
		MaxResults    int     `json:"maxResults"`
	}
	search := NewContextTextTool("memory_search", "Search Project memory in Projects, or Global and current Bot memory elsewhere. Select summaries explicitly.",
		map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"required":             []string{"query"},
			"properties": map[string]any{
				"scope":         memoryScopeSchema(),
				"query":         map[string]any{"type": "string", "minLength": 1, "description": "Text to search for."},
				"path":          map[string]any{"type": "string", "description": "Optional memory-relative file or directory path."},
				"caseSensitive": map[string]any{"type": "boolean", "description": "Whether matching is case-sensitive (default false)."},
				"maxResults":    map[string]any{"type": "integer", "minimum": 1, "maximum": memorySearchMax, "description": "Maximum matching lines to return (default 50)."},
			},
		}, true, func(ctx context.Context, source TaskContext, args searchArgs) (string, error) {
			access, err := m.access(ctx, botID, source.ConversationID)
			if err != nil {
				return "", err
			}
			var scope string
			if args.Scope != nil {
				scope = *args.Scope
				if scope == "" {
					return "", errMemoryScope
				}
			}
			target, err := access.resolve(botID, scope, args.Path, true, false)
			if err != nil {
				return "", err
			}
			return m.search(target, args.Query, args.CaseSensitive, args.MaxResults, secrets)
		})
	native := search.native(func(_ context.Context, api durable.ToolExecutionAPI) (TaskContext, error) {
		return TaskContext{ConversationID: int64(api.ConversationID())}, nil
	})
	read := m.wrapFileTool(tools.CreateReadTool(nil), "memory_read", "Read a file inside dex's long-term memory folder using a memory-relative path such as MEMORY.md, projects/foo.md, or agents/<botId>/MEMORY.md.", botID, secrets, false, durable.ReplaySafe)
	write := m.wrapFileTool(tools.CreateWriteTool(), "memory_write", "Write a file inside dex's long-term memory folder, creating parent directories as needed. Cannot write inside .git, symlinks, or other bots' folders.", botID, secrets, true, durable.ReplayUnsafe)
	edit := m.wrapFileTool(tools.CreateEditTool(), "memory_edit", "Edit an existing file inside dex's long-term memory folder using exact, non-overlapping replacements.", botID, secrets, false, durable.ReplayUnsafe)
	return []*durable.ToolRegistration{
		cliTools.Expose(native, search, true),
		cliTools.Expose(read, cliFileTool(read, nil), true),
		cliTools.Expose(write, cliFileTool(write, nil), false),
		cliTools.Expose(edit, cliFileTool(edit, nil), false),
	}
}

func (m *memoryRepo) wrapFileTool(base *durable.ToolRegistration, name, desc, botID string, secrets vault.Snapshot, allowCreate bool, replay durable.ToolReplay) *durable.ToolRegistration {
	schema := base.ToolSchema
	schema.Name = name
	schema.Description = desc
	props, _ := schema.Parameters["properties"].(map[string]any)
	props["scope"] = memoryScopeSchema()
	return &durable.ToolRegistration{
		ToolSchema: schema,
		Replay:     replay,
		Execute: func(ctx context.Context, raw any, api durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
			args, err := durable.FromJSONValue[map[string]any](raw)
			if err != nil {
				return durable.ToolExecutionResult{}, err
			}
			access, err := m.access(ctx, botID, int64(api.ConversationID()))
			if err != nil {
				return durable.ToolExecutionResult{}, err
			}
			rawPath, _ := args["path"].(string)
			scope, ok := args["scope"].(string)
			if _, present := args["scope"]; present && (!ok || scope == "") {
				return durable.ToolExecutionResult{}, errMemoryScope
			}
			target, err := access.resolve(botID, scope, rawPath, false, replay == durable.ReplayUnsafe)
			if err != nil {
				return durable.ToolExecutionResult{}, err
			}
			rel, err := confineRegularFile(m.Dir, target.rel, "memory", allowCreate)
			if err != nil {
				return durable.ToolExecutionResult{}, err
			}
			cloned := maps.Clone(args)
			delete(cloned, "scope")
			cloned["path"] = rel
			env := envnode.NewNodeExecutionEnv(envnode.ExecutionEnvOptions{Cwd: m.Dir})
			absolute := filepath.Join(m.Dir, filepath.FromSlash(rel))
			var files durableenv.ExecutionEnv = confinedFileEnv{env, absolute}
			if target.summary {
				if !allowCreate {
					if _, err := m.readSummary(rel, secrets); err != nil {
						return durable.ToolExecutionResult{}, err
					}
				}
				files = summaryEnv{files, secrets}
			}
			return base.Execute(ctx, cloned, memoryToolAPI{ToolExecutionAPI: api, env: files})
		},
	}
}

func (m *memoryRepo) confineFile(botID, raw string, allowCreate bool) (string, error) {
	rel, err := resolveMemoryRelPath(botID, raw, false)
	if err != nil {
		return "", err
	}
	return confineRegularFile(m.Dir, rel, "memory", allowCreate)
}

func confineRegularFile(dir, rel, store string, allowCreate bool) (string, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer func() { _ = root.Close() }()

	// Verify no existing ancestor is a symlink.
	parts := strings.Split(rel, "/")
	for i := 1; i < len(parts); i++ {
		ancestor := filepath.FromSlash(strings.Join(parts[:i], "/"))
		info, statErr := root.Lstat(ancestor)
		if errors.Is(statErr, os.ErrNotExist) {
			if allowCreate {
				break
			}
			return "", statErr
		}
		if statErr != nil {
			return "", statErr
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return "", fmt.Errorf("symlinks are not allowed in %s", store)
		}
	}

	localRel := filepath.FromSlash(rel)
	info, err := root.Lstat(localRel)
	if errors.Is(err, os.ErrNotExist) && allowCreate {
		return rel, nil
	}
	if err != nil {
		return "", err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s file must be a regular non-symlink file", store)
	}
	return rel, nil
}

func resolveMemoryRelPath(botID, raw string, allowRoot bool) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(botID, "project-") {
		if trimmed == "" && !allowRoot {
			return "", errors.New("memory path is required")
		}
		if trimmed != "" && !filepath.IsLocal(trimmed) {
			return "", errors.New("invalid project memory path")
		}
		prefix := "agents/" + botID
		if trimmed != prefix && !strings.HasPrefix(trimmed, prefix+"/") {
			trimmed = path.Join(prefix, trimmed)
		}
		if clean := path.Clean(trimmed); clean != prefix && !strings.HasPrefix(clean, prefix+"/") {
			return "", errors.New("invalid project memory path")
		}
	}
	if trimmed == "" || trimmed == "." {
		if allowRoot {
			return ".", nil
		}
		return "", errors.New("memory path is required")
	}
	if strings.HasPrefix(trimmed, "/") || filepath.IsAbs(trimmed) || runner.IsAbsPath(trimmed) {
		return "", errors.New("memory path must be relative to the memory directory")
	}
	clean := path.Clean(filepath.ToSlash(trimmed))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, "/") || !filepath.IsLocal(filepath.FromSlash(clean)) {
		return "", fmt.Errorf("memory path %q escapes the memory directory", raw)
	}
	for part := range strings.SplitSeq(clean, "/") {
		if strings.EqualFold(part, ".git") {
			return "", errors.New("access to .git inside memory is forbidden")
		}
	}
	if owner, scoped := memoryAgentOwner(clean); scoped {
		if owner == "" {
			if allowRoot {
				return clean + "/" + botID, nil
			}
			return "", errors.New("agents path must target your own bot directory")
		}
		if !allowRoot && strings.EqualFold(path.Dir(clean), "agents") {
			return "", errors.New("memory path must name a file below the scope root")
		}
		if !strings.EqualFold(owner, botID) {
			return "", fmt.Errorf("access to agents/%s is forbidden for bot %s", owner, botID)
		}
	}
	return clean, nil
}

// Apply the same private-folder rule to explicit paths and paths found by search.
func memoryAgentOwner(rel string) (owner string, scoped bool) {
	first, rest, _ := strings.Cut(rel, "/")
	owner, _, _ = strings.Cut(rest, "/")
	return owner, strings.EqualFold(first, "agents")
}

func (m *memoryRepo) search(target memoryTarget, query string, caseSensitive bool, maxResults int, secrets vault.Snapshot) (string, error) {
	if query == "" {
		return "", errors.New("query is required")
	}
	start := target.rel
	maxResults = min(cmp.Or(maxResults, memorySearchDefault), memorySearchMax)

	root, err := os.OpenRoot(m.Dir)
	if err != nil {
		return "", err
	}
	defer func() { _ = root.Close() }()

	if start != "." {
		for parent := path.Dir(start); parent != "."; parent = path.Dir(parent) {
			info, err := root.Lstat(filepath.FromSlash(parent))
			if errors.Is(err, os.ErrNotExist) {
				return "No matches found.", nil
			}
			if err != nil {
				return "", err
			}
			if !info.IsDir() {
				return "", errors.New("invalid memory directory")
			}
		}
		info, err := root.Lstat(filepath.FromSlash(start))
		if _, scoped := memoryAgentOwner(start); errors.Is(err, os.ErrNotExist) && scoped {
			return "No matches found.", nil
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 || target.summary && !info.Mode().IsRegular() {
			return "", errors.New("invalid memory search target")
		}
	}

	needle := query
	if !caseSensitive {
		needle = strings.ToLower(query)
	}
	var matches []string
	truncated := false
	err = fs.WalkDir(root.FS(), start, func(rel string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if strings.EqualFold(d.Name(), ".git") || d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if owner, scoped := memoryAgentOwner(rel); scoped && !target.summary && (target.global || owner != "" && !strings.EqualFold(owner, target.owner)) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		localRel := filepath.FromSlash(rel)
		info, statErr := root.Lstat(localRel)
		if statErr != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return nil
		}
		data, readErr := root.ReadFile(localRel)
		if readErr != nil {
			return readErr
		}
		if target.summary {
			if err := validateSummary(string(data), secrets); err != nil {
				return err
			}
			rel = "SUMMARY.md"
		}
		lineNo := 0
		for line := range strings.Lines(strings.ReplaceAll(string(data), "\r\n", "\n")) {
			lineNo++
			trimmedLine := strings.TrimSuffix(line, "\n")
			haystack := trimmedLine
			if !caseSensitive {
				haystack = strings.ToLower(haystack)
			}
			if strings.Contains(haystack, needle) {
				matches = append(matches, fmt.Sprintf("%s:%d: %s", rel, lineNo, trimmedLine))
				if len(matches) >= maxResults {
					truncated = true
					return fs.SkipAll
				}
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if len(matches) == 0 {
		return "No matches found.", nil
	}
	out := strings.Join(matches, "\n")
	if truncated {
		out += fmt.Sprintf("\n\n[Search reached limit of %d matches.]", maxResults)
	}
	return out, nil
}

// RemoveBotMemory reclaims the current private memory without rewriting shared Git history.
func (a *Bots) RemoveBotMemory(ctx context.Context, id string) error {
	return a.memory.removeBot(ctx, a.config.DataDir, id)
}

// RemoveBotMemory operates under an already-held offline workspace lock.
func RemoveBotMemory(ctx context.Context, dataDir, id string) error {
	env := map[string]string{}
	for _, v := range os.Environ() {
		key, val, _ := strings.Cut(v, "=")
		env[key] = val
	}
	return newMemoryRepo(filepath.Join(dataDir, "memory"), env).removeBot(ctx, dataDir, id)
}

func (m *memoryRepo) removeBot(ctx context.Context, dataDir, id string) error {
	if !botIDPattern.MatchString(id) || id == "default" {
		return ErrInvalidInput
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	root, err := os.OpenRoot(dataDir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	if err := privatepath.CheckDir(root, "memory"); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	hasGit := true
	if err := privatepath.CheckDir(root, "memory", ".git"); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		hasGit = false
	} else if _, err := exec.LookPath("git"); err != nil {
		return err
	}
	path := filepath.Join("agents", id)
	full := filepath.Join("memory", path)
	if err := privatepath.CheckDir(root, "memory", "agents", id); err == nil {
		if err := root.RemoveAll(full); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if _, err := root.Lstat(full); !errors.Is(err, os.ErrNotExist) {
		return errors.Join(errors.New("private memory not removed"), err)
	}
	summary := summaryPath(id)
	if err := privatepath.CheckDir(root, "memory", "agents", ".project-shared"); err == nil {
		if err := root.Remove(filepath.Join("memory", summary)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if !hasGit {
		return nil
	}
	git := func(args ...string) (string, error) {
		return m.git(ctx, append([]string{"--no-optional-locks", "--literal-pathspecs", "-c", "commit.gpgsign=false"}, args...)...)
	}
	for _, rel := range []string{path, summary} {
		dirty, err := git("diff", "--name-only", "--", rel)
		if err != nil {
			return err
		}
		if dirty != "" {
			if _, err := git("add", "-A", "--", rel); err != nil {
				return err
			}
		}
		staged, err := git("diff", "--cached", "--name-only", "--", rel)
		if err != nil {
			return err
		}
		if staged != "" {
			if _, err := git("-c", "user.name=dex", "-c", "user.email=dex@localhost", "commit", "--quiet", "-m", "Remove memory for deleted bot "+id, "--", rel); err != nil {
				return err
			}
		}
		status, err := git("status", "--porcelain", "--", rel)
		if err != nil {
			return err
		}
		if status != "" {
			return errors.New("private memory deletion still pending in Git")
		}
	}
	return nil
}
