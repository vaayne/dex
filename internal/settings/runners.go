package settings

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

const maxRunnerIDLen = 32

var runnerIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// reservedRunnerIDs cannot be assigned as a Runner ID: "local" selects the built-in
// control host, "probe" and "ssh-config" collide with static /api/settings/runners/*
// routes, and "default", "new", and "all" are reserved sentinel values.
var reservedRunnerIDs = []string{
	runner.LocalID,
	"probe",
	"ssh-config",
	"default",
	"new",
	"all",
}

var (
	// ErrNotFound means the requested execution environment does not exist.
	ErrNotFound = errors.New("execution environment not found")
	// ErrConflict means an execution environment cannot be modified or deleted in its current state.
	ErrConflict = errors.New("execution environment conflict")
)

// Runner is the public view of a saved execution environment without its write-only secret.
type Runner struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Description string         `json:"desc,omitempty"`
	Kind        runner.Kind    `json:"kind"`
	Config      jsontext.Value `json:"config"`
	SecretSet   bool           `json:"secretSet"`
	CreatedAt   int64          `json:"createdAt"`
	UpdatedAt   int64          `json:"updatedAt"`
}

// RunnerInput creates or updates an execution environment.
// ID is optional on create and cannot change on update.
type RunnerInput struct {
	ID          string
	Name        string
	Description *string
	Kind        string
	Config      []byte
	Secret      string
}

// ListRunners returns all configured execution environments in creation order.
func (s *Service) ListRunners(ctx context.Context) ([]Runner, error) {
	rows, err := s.q.ListRunners(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Runner, 0, len(rows))
	for _, row := range rows {
		env, err := runnerView(row)
		if err != nil {
			return nil, err
		}
		out = append(out, env)
	}
	return out, nil
}

// OwnedHostRunners lists only the active administrator's host Runners.
func (s *Service) OwnedHostRunners(ctx context.Context, owner string) ([]Runner, error) {
	rows, err := s.q.ListOwnedHostRunners(ctx, owner)
	if err != nil {
		return nil, err
	}
	out := make([]Runner, 0, len(rows))
	for _, row := range rows {
		view, err := runnerView(row)
		if err != nil {
			return nil, err
		}
		out = append(out, view)
	}
	return out, nil
}

// CreateRunner validates and persists a new execution environment.
func (s *Service) CreateRunner(ctx context.Context, in RunnerInput) (Runner, error) {
	return s.CreateOwnedRunner(ctx, "owner", in)
}

// CreateOwnedRunner assigns the new host Runner to its administrator.
func (s *Service) CreateOwnedRunner(ctx context.Context, owner string, in RunnerInput) (Runner, error) {
	desc, err := normalizeRunnerDescription(in.Description)
	if err != nil {
		return Runner{}, err
	}
	customID := strings.TrimSpace(in.ID)
	if customID != "" {
		if customID, err = validateCustomRunnerID(customID); err != nil {
			return Runner{}, err
		}
	}
	name, kind, configJSON, err := s.prepareRunnerInput(cmp.Or(customID, "probe"), in, in.Secret)
	if err != nil {
		return Runner{}, err
	}
	now := time.Now().UnixMilli()
	params := sqlc.CreateRunnerParams{
		OwnerID:     owner,
		Name:        name,
		Description: desc.String,
		Kind:        string(kind),
		Config:      configJSON,
		Secret:      strings.TrimSpace(in.Secret),
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if customID != "" {
		params.ID = customID
		row, err := s.q.CreateRunner(ctx, params)
		if isUniqueConstraintErr(err) {
			return Runner{}, fmt.Errorf("%w: a Runner with the ID %q already exists", ErrConflict, customID)
		}
		if err != nil {
			return Runner{}, err
		}
		return runnerView(row)
	}
	existing, err := s.q.ListRunners(ctx)
	if err != nil {
		return Runner{}, err
	}
	used := make(map[string]bool, len(existing))
	for _, r := range existing {
		used[r.ID] = true
	}
	base := slugifyRunnerID(name)
	suffix := 1
	const maxInsertAttempts = 64
	for range maxInsertAttempts {
		var cand string
		if base != "" {
			for {
				cand = slugWithSuffix(base, suffix)
				suffix++
				if !used[cand] && !isReservedRunnerID(cand) {
					break
				}
			}
		} else {
			for {
				cand, err = randomRunnerID()
				if err != nil {
					return Runner{}, err
				}
				if !used[cand] {
					break
				}
			}
		}
		params.ID = cand
		row, err := s.q.CreateRunner(ctx, params)
		if err == nil {
			return runnerView(row)
		}
		if isUniqueConstraintErr(err) {
			used[cand] = true
			continue
		}
		return Runner{}, err
	}
	// Fallback to random short ID if concurrent slug collisions exhausted attempts.
	for range 16 {
		cand, err := randomRunnerID()
		if err != nil {
			return Runner{}, err
		}
		params.ID = cand
		row, err := s.q.CreateRunner(ctx, params)
		if err == nil {
			return runnerView(row)
		}
		if isUniqueConstraintErr(err) {
			continue
		}
		return Runner{}, err
	}
	return Runner{}, fmt.Errorf("%w: could not allocate a unique Runner ID", ErrConflict)
}

// UpdateRunner saves an environment and reports whether to invalidate runtime state.
func (s *Service) UpdateRunner(ctx context.Context, id string, in RunnerInput) (Runner, bool, error) {
	if strings.TrimSpace(id) == "" {
		return Runner{}, false, ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	saved, err := s.q.GetRunner(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return Runner{}, false, ErrNotFound
	}
	if err != nil {
		return Runner{}, false, err
	}
	if strings.TrimSpace(in.Kind) != saved.Kind {
		return Runner{}, false, fmt.Errorf("%w: environment kind cannot change after creation", ErrInvalid)
	}
	if requestedID := strings.TrimSpace(in.ID); requestedID != "" && requestedID != saved.ID {
		return Runner{}, false, fmt.Errorf("%w: Runner ID cannot change after creation", ErrInvalid)
	}
	desc, err := normalizeRunnerDescription(in.Description)
	if err != nil {
		return Runner{}, false, err
	}
	secret := saved.Secret
	if trimmed := strings.TrimSpace(in.Secret); trimmed != "" {
		secret = trimmed
	}
	name, kind, configJSON, err := s.prepareRunnerInput(id, in, secret)
	if err != nil {
		return Runner{}, false, err
	}
	if kind == runner.KindRunner && configJSON != saved.Config {
		return Runner{}, false, fmt.Errorf("%w: machine transport cannot change after creation", ErrInvalid)
	}
	// The runtime uses UpdatedAt in environment stamps. Keep it for description-only saves.
	runtimeChanged := !desc.Valid || name != saved.Name || configJSON != saved.Config || secret != saved.Secret
	updatedAt := saved.UpdatedAt
	if runtimeChanged {
		updatedAt = time.Now().UnixMilli()
	}
	row, err := s.q.UpdateRunner(ctx, sqlc.UpdateRunnerParams{
		Name:        name,
		Description: desc,
		Kind:        string(kind),
		Config:      configJSON,
		Secret:      secret,
		UpdatedAt:   updatedAt,
		ID:          id,
	})
	if err != nil {
		return Runner{}, false, err
	}
	if runtimeChanged {
		_ = s.envs.Changed(ctx, runner.SpecFromRow(saved), new(runner.SpecFromRow(row)))
	}
	view, err := runnerView(row)
	return view, runtimeChanged, err
}

// DeleteRunner removes a Runner unless an active Bot or a CLI provider uses it.
func (s *Service) DeleteRunner(ctx context.Context, id string) error {
	if strings.TrimSpace(id) == "" {
		return ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	saved, err := s.q.GetRunner(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if protected, err := s.envs.ProtectedRunner(ctx, id); err != nil {
		return err
	} else if protected {
		return fmt.Errorf("%w: use Docker Runner management", ErrConflict)
	}
	rows, err := s.q.DeleteRunnerIfUnused(ctx, id)
	if err != nil {
		return err
	}
	if rows == 0 {
		if _, getErr := s.q.GetRunner(ctx, id); errors.Is(getErr, sql.ErrNoRows) {
			return ErrNotFound
		}
		hasCLIs, err := s.q.RunnerHasCLIProviders(ctx, id)
		if err != nil {
			return err
		}
		if hasCLIs {
			return fmt.Errorf("%w: remove the CLI providers that use %q first", ErrConflict, saved.Name)
		}
		users, listErr := s.q.ListActiveBotsByRunner(ctx, id)
		if listErr != nil {
			return listErr
		}
		return fmt.Errorf("%w: execution environment %q is used by %d active bot(s)", ErrConflict, saved.Name, max(1, len(users)))
	}
	if s.envs != nil {
		_ = s.envs.Changed(ctx, runner.SpecFromRow(saved), nil)
	}
	return nil
}

// TestRunner probes connectivity and platform metadata for environment id.
func (s *Service) TestRunner(ctx context.Context, id string) (runner.TestResult, error) {
	if strings.TrimSpace(id) == "" {
		return runner.TestResult{}, ErrNotFound
	}
	row, err := s.q.GetRunner(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return runner.TestResult{}, ErrNotFound
	}
	if err != nil {
		return runner.TestResult{}, err
	}
	if s.envs == nil {
		return runner.TestResult{}, errors.New("execution environment manager is not configured")
	}
	spec := runner.SpecFromRow(row)
	res, err := s.envs.Probe(ctx, &spec, spec)
	return res, wrapInvalidConfig(err)
}

// ProbeRunner tests connectivity for an unsaved or edited environment input without persisting changes.
func (s *Service) ProbeRunner(ctx context.Context, user, existingID string, in RunnerInput) (runner.TestResult, error) {
	if s.envs == nil {
		return runner.TestResult{}, errors.New("execution environment manager is not configured")
	}
	id := strings.TrimSpace(existingID)
	kind := runner.Kind(strings.TrimSpace(in.Kind))
	secret := strings.TrimSpace(in.Secret)
	var savedSpec *runner.Spec
	if id != "" {
		saved, err := s.q.GetRunner(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return runner.TestResult{}, ErrNotFound
		}
		if err != nil {
			return runner.TestResult{}, err
		}
		if saved.OwnerID != user {
			return runner.TestResult{}, runner.ErrRunnerDenied
		}
		spec := runner.SpecFromRow(saved)
		savedSpec = &spec
		if secret == "" && spec.Kind == kind {
			secret = spec.Secret
		}
	}
	res, err := s.envs.Probe(ctx, savedSpec, runner.Spec{
		ID:     id,
		Kind:   kind,
		Config: normalizeRawJSON(in.Config),
		Secret: secret,
	})
	return res, wrapInvalidConfig(err)
}

// ForgetRunnerHostKey removes saved SSH known_hosts entries for environment id so the next connect re-trusts via TOFU.
func (s *Service) ForgetRunnerHostKey(ctx context.Context, id string) error {
	trimmedID := strings.TrimSpace(id)
	if trimmedID == "" {
		return ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	saved, err := s.q.GetRunner(ctx, trimmedID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if s.envs == nil {
		return errors.New("execution environment manager is not configured")
	}
	return wrapInvalidConfig(s.envs.ForgetHostKey(runner.SpecFromRow(saved)))
}

func (s *Service) prepareRunnerInput(envID string, in RunnerInput, secret string) (string, runner.Kind, string, error) {
	name := strings.TrimSpace(in.Name)
	if n := utf8.RuneCountInString(name); n < 1 || n > 60 {
		return "", "", "", fmt.Errorf("%w: name must be 1 to 60 characters", ErrInvalid)
	}
	if strings.EqualFold(name, runner.LocalID) {
		return "", "", "", fmt.Errorf("%w: %q is reserved for the built-in Local Runner", ErrInvalid, name)
	}
	if s.envs == nil {
		return "", "", "", errors.New("execution environment manager is not configured")
	}
	kind := runner.Kind(strings.TrimSpace(in.Kind))
	normalizedCfg, err := s.envs.Normalize(runner.Spec{
		ID:     envID,
		Kind:   kind,
		Config: normalizeRawJSON(in.Config),
		Secret: strings.TrimSpace(secret),
	})
	if err != nil {
		return "", "", "", wrapInvalidConfig(err)
	}
	return name, kind, normalizedCfg, nil
}

func isReservedRunnerID(id string) bool {
	return runner.ReservedDockerRunnerID(id) || slices.Contains(reservedRunnerIDs, id)
}

func validateCustomRunnerID(raw string) (string, error) {
	id := strings.TrimSpace(raw)
	if !runnerIDPattern.MatchString(id) {
		return "", fmt.Errorf("%w: ID must be 1 to 32 lowercase letters, digits, or hyphens, starting with a letter or digit", ErrInvalid)
	}
	if isReservedRunnerID(id) {
		return "", fmt.Errorf("%w: %q is a reserved Runner ID; choose another ID", ErrInvalid, id)
	}
	return id, nil
}

func slugifyRunnerID(name string) string {
	var b strings.Builder
	b.Grow(min(len(name), maxRunnerIDLen))
	prevDash := true
	for _, r := range strings.ToLower(name) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			if b.Len() >= maxRunnerIDLen {
				break
			}
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash {
			if b.Len() >= maxRunnerIDLen {
				break
			}
			b.WriteByte('-')
			prevDash = true
		}
	}
	slug := strings.TrimRight(b.String(), "-")
	if slug == "" || isReservedRunnerID(slug) {
		return ""
	}
	return slug
}

func slugWithSuffix(base string, n int) string {
	if n <= 1 {
		return base
	}
	suffix := "-" + strconv.Itoa(n)
	maxBase := maxRunnerIDLen - len(suffix)
	if len(base) > maxBase {
		base = strings.TrimRight(base[:maxBase], "-")
	}
	return base + suffix
}

func randomRunnerID() (string, error) {
	var buf [4]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return "r-" + hex.EncodeToString(buf[:]), nil
}

func isUniqueConstraintErr(err error) bool {
	if sqliteErr, ok := errors.AsType[*sqlite.Error](err); ok {
		code := sqliteErr.Code()
		return code == sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY || code == sqlite3.SQLITE_CONSTRAINT_UNIQUE
	}
	return false
}

func normalizeRunnerDescription(raw *string) (sql.NullString, error) {
	if raw == nil {
		return sql.NullString{}, nil
	}
	if utf8.RuneCountInString(*raw) > 500 {
		return sql.NullString{}, fmt.Errorf("%w: description must be at most 500 characters", ErrInvalid)
	}
	desc := strings.TrimSpace(strings.ReplaceAll(*raw, "\r\n", "\n"))
	if strings.ContainsFunc(desc, func(r rune) bool { return r != '\n' && r != '\t' && unicode.IsControl(r) }) {
		return sql.NullString{}, fmt.Errorf("%w: description must be plain text", ErrInvalid)
	}
	return sql.NullString{String: desc, Valid: true}, nil
}

func normalizeRawJSON(raw []byte) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return "{}"
	}
	return trimmed
}

func wrapInvalidConfig(err error) error {
	if errors.Is(err, runner.ErrInvalidConfig) {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	return err
}

func runnerView(row sqlc.Runner) (Runner, error) {
	rawCfg := strings.TrimSpace(row.Config)
	if rawCfg == "" || rawCfg == "null" {
		rawCfg = "{}"
	}
	cfg := jsontext.Value(rawCfg)
	if !cfg.IsValid() {
		return Runner{}, fmt.Errorf("%w: invalid stored environment config", ErrInvalid)
	}
	return Runner{
		ID:          row.ID,
		Name:        row.Name,
		Description: row.Description,
		Kind:        runner.Kind(row.Kind),
		Config:      cfg,
		SecretSet:   row.Secret != "",
		CreatedAt:   row.CreatedAt,
		UpdatedAt:   row.UpdatedAt,
	}, nil
}

// SessionRunners lists the execution environments for the sessions of botID: the
// Runner of the bot workdir first, then local and the other registered environments.
// It has no configuration and no secrets.
func (s *Service) SessionRunners(ctx context.Context, botID string) ([]engine.RunnerInfo, error) {
	bot, err := s.q.GetBot(ctx, botID)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.ListRunners(ctx)
	if err != nil {
		return nil, err
	}
	own := engine.RunnerInfo{ID: runner.LocalID, Name: runner.LocalID, Kind: string(runner.KindLocal), Default: true, Status: s.envs.Status(ctx, botID, "")}
	out := []engine.RunnerInfo{own}
	if bot.RunnerID != "" {
		out = append(out, engine.RunnerInfo{ID: runner.LocalID, Name: runner.LocalID, Kind: string(runner.KindLocal), Status: "available"})
	}
	for _, r := range rows {
		if r.ID == bot.RunnerID {
			out[0].ID, out[0].Name, out[0].Kind, out[0].Description = r.ID, r.Name, r.Kind, r.Description
			continue
		}
		if runner.IsRegisteredKind(runner.Kind(r.Kind)) {
			out = append(out, engine.RunnerInfo{ID: r.ID, Name: r.Name, Description: r.Description, Kind: r.Kind, Status: s.envs.Status(ctx, botID, r.ID)})
		}
	}
	return out, nil
}
