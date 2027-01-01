// Package vault stores and resolves control-host secrets.
package vault

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/vaayne/dex/internal/db"

	"filippo.io/age"

	"github.com/vaayne/dex/internal/db/sqlc"
)

var namePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
var inlineRef = regexp.MustCompile(`\$\{vault:([A-Za-z_][A-Za-z0-9_]*)\}`)
var ErrInvalid = errors.New("invalid vault entry")

type MissingError struct{ Name string }

func (e *MissingError) Error() string {
	return fmt.Sprintf("vault secret %q is missing; ask the user to add it in Settings", e.Name)
}

type Metadata struct {
	Name      string    `json:"name"`
	Scope     string    `json:"scope"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// entry is the plaintext form of a legacy age file value and of a decrypted row.
type entry struct {
	Value     string    `json:"value"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// Entry kinds in vault_entries.
const (
	kindDex        = "dex"
	kindAgent      = "agent"
	kindCredential = "credential"
	kindMCP        = "mcp"
)

// Store keeps age-encrypted values in control.sqlite. The age identity stays in
// <data dir>/vault/identity.txt, so a copy of the database alone grants nothing.
// Dex runs one process per data directory, so the Store needs no cross-process locking.
type Store struct {
	q        *sqlc.Queries
	conn     *sql.DB
	dir      string
	identity *age.X25519Identity // nil when encrypted data exists and identity.txt is missing
}

// Open loads identity.txt. When the file is missing and no encrypted data exists, it creates a new
// identity. When the file is missing and encrypted data exists, Open still succeeds, and every
// encrypt and decrypt returns the restore hint. A copy of the data never gets a replacement key.
func Open(ctx context.Context, conn *sql.DB, dataDir string) (*Store, error) {
	s := &Store{conn: conn, q: sqlc.New(conn), dir: filepath.Join(dataDir, "vault")}
	identity, err := s.readIdentity()
	if err == nil {
		s.identity = identity
		return s, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	count, err := s.q.VaultCountEntries(ctx)
	if err != nil {
		return nil, err
	}
	files, err := s.legacyFiles()
	if err != nil {
		return nil, err
	}
	if count != 0 || len(files) != 0 {
		return s, nil
	}
	if s.identity, err = s.createIdentity(); err != nil {
		return nil, err
	}
	return s, nil
}

// Stamp changes after every write to a dex or agent entry. Credential and MCP grant writes do not
// change it. A read error returns the stable value "vault-error", so a refused configuration is not
// retried in a loop. The next successful read gives a different stamp.
func (s *Store) Stamp(ctx context.Context) string {
	rev, err := s.q.VaultRevision(ctx)
	if err != nil {
		return "vault-error"
	}
	return "vault:" + strconv.FormatInt(rev, 10)
}

// LoadRuntime reads only live references granted to this Project at conversion.
func (s *Store) LoadRuntime(ctx context.Context, runtimeKey string) (Snapshot, error) {
	rows, err := s.q.RuntimeVaultEntries(ctx, runtimeKey)
	if err != nil {
		return Snapshot{}, err
	}
	wide, narrow := map[string]entry{}, map[string]entry{}
	for _, row := range rows {
		value, err := s.decrypt(row.Ciphertext)
		if err != nil {
			return Snapshot{}, err
		}
		entries := wide
		if row.Kind == kindAgent {
			entries = narrow
		}
		entries[row.Name] = entry{Value: value, UpdatedAt: time.UnixMilli(row.UpdatedAt).UTC()}
	}
	return snapshot(wide, narrow), nil
}

// Load reads the dex level and the bot level.
func (s *Store) Load(ctx context.Context, botID string) (Snapshot, error) {
	wide, err := s.read(ctx, s.q, kindDex, "")
	if err != nil {
		return Snapshot{}, err
	}
	narrow, err := s.read(ctx, s.q, kindAgent, botID)
	if err != nil {
		return Snapshot{}, err
	}
	return snapshot(wide, narrow), nil
}

func (s *Store) Edit(ctx context.Context, botID, scope, name string, value *string) error {
	if !namePattern.MatchString(name) || (scope != kindDex && scope != kindAgent) || (value != nil && strings.ContainsRune(*value, 0)) {
		return ErrInvalid
	}
	owner := ""
	if scope == kindAgent {
		if err := db.CheckBotWrite(ctx, s.q, botID); err != nil {
			return err
		}
		owner = botID
	}
	return s.edit(ctx, scope, owner, name, value, true)
}

func (s *Store) edit(ctx context.Context, kind, owner, name string, value *string, bump bool) error {
	var ciphertext []byte
	if value != nil {
		var err error
		if ciphertext, err = s.encrypt(*value); err != nil {
			return err
		}
	}
	return s.inTx(ctx, func(q *sqlc.Queries) error {
		if kind == kindAgent {
			if err := q.LockBotWriter(ctx); err != nil {
				return err
			}
			exists, err := q.BotExists(ctx, owner)
			if err != nil {
				return err
			}
			if !exists {
				return sql.ErrNoRows
			}
		}
		changed := int64(1)
		if value == nil {
			var err error
			changed, err = q.VaultDeleteEntry(ctx, sqlc.VaultDeleteEntryParams{Kind: kind, Owner: owner, Name: name})
			if err != nil {
				return err
			}
		} else if err := q.VaultUpsertEntry(ctx, sqlc.VaultUpsertEntryParams{Kind: kind, Owner: owner, Name: name, Ciphertext: ciphertext, UpdatedAt: time.Now().UnixMilli()}); err != nil {
			return err
		}
		if changed == 0 || !bump {
			return nil
		}
		return q.VaultBumpRevision(ctx)
	})
}

func (s *Store) inTx(ctx context.Context, write func(*sqlc.Queries) error) error {
	tx, err := s.conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := write(s.q.WithTx(tx)); err != nil {
		return err
	}
	return tx.Commit()
}

// Credential reads a control-service credential. Tools and the vault UI cannot resolve these entries.
func (s *Store) Credential(ctx context.Context, name string) (string, error) {
	return s.get(ctx, kindCredential, "", name)
}

// PutCredential writes a control-service credential through q, inside the caller's transaction.
func (s *Store) PutCredential(ctx context.Context, q *sqlc.Queries, name, value string) error {
	ciphertext, err := s.encrypt(value)
	if err != nil {
		return err
	}
	return q.VaultUpsertEntry(ctx, sqlc.VaultUpsertEntryParams{Kind: kindCredential, Name: name, Ciphertext: ciphertext, UpdatedAt: time.Now().UnixMilli()})
}

// DeleteCredentials removes credentials through q, usually inside the caller's transaction.
// Empty names are skipped.
func DeleteCredentials(ctx context.Context, q *sqlc.Queries, names ...string) error {
	for _, name := range names {
		if name == "" {
			continue
		}
		if _, err := q.VaultDeleteEntry(ctx, sqlc.VaultDeleteEntryParams{Kind: kindCredential, Name: name}); err != nil {
			return err
		}
	}
	return nil
}

// MCPGrant stores credentials apart from the user vault and its reference resolver.
func (s *Store) MCPGrant(ctx context.Context, key [32]byte) (string, error) {
	return s.get(ctx, kindMCP, "", hex.EncodeToString(key[:]))
}

func (s *Store) SaveMCPGrant(ctx context.Context, key [32]byte, value string) error {
	return s.edit(ctx, kindMCP, "", hex.EncodeToString(key[:]), &value, false)
}

// SaveScopedMCPGrant checks the Bot and its declaration under the same writer that stores the grant.
func (s *Store) SaveScopedMCPGrant(ctx context.Context, scopeID, serverName string, key [32]byte, value string) error {
	if scopeID == "" {
		return s.SaveMCPGrant(ctx, key, value)
	}
	ciphertext, err := s.encrypt(value)
	if err != nil {
		return err
	}
	return s.inTx(ctx, func(q *sqlc.Queries) error {
		if err := q.LockBotWriter(ctx); err != nil {
			return err
		}
		exists, err := q.BotExists(ctx, scopeID)
		if err != nil {
			return err
		}
		if !exists {
			return sql.ErrNoRows
		}
		if _, err := q.GetMCPServer(ctx, sqlc.GetMCPServerParams{BotID: scopeID, Name: serverName}); err != nil {
			return err
		}
		return q.VaultUpsertEntry(ctx, sqlc.VaultUpsertEntryParams{Kind: kindMCP, Name: hex.EncodeToString(key[:]), Ciphertext: ciphertext, UpdatedAt: time.Now().UnixMilli()})
	})
}

// Exact reads a secret at one level. Bot entries cannot change shared clients.
func (s *Store) Exact(ctx context.Context, botID, name string) (string, error) {
	kind := kindDex
	if botID != "" {
		kind = kindAgent
	}
	value, err := s.get(ctx, kind, botID, name)
	if err != nil {
		return "", err
	}
	if value == "" {
		return "", &MissingError{Name: name}
	}
	return value, nil
}

// get returns "" for a missing entry.
func (s *Store) get(ctx context.Context, kind, owner, name string) (string, error) {
	row, err := s.q.VaultGetEntry(ctx, sqlc.VaultGetEntryParams{Kind: kind, Owner: owner, Name: name})
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return s.decrypt(row.Ciphertext)
}

func (s *Store) read(ctx context.Context, q *sqlc.Queries, kind, owner string) (map[string]entry, error) {
	rows, err := q.VaultListEntries(ctx, sqlc.VaultListEntriesParams{Kind: kind, Owner: owner})
	if err != nil {
		return nil, err
	}
	entries := make(map[string]entry, len(rows))
	for _, row := range rows {
		value, err := s.decrypt(row.Ciphertext)
		if err != nil {
			return nil, err
		}
		entries[row.Name] = entry{Value: value, UpdatedAt: time.UnixMilli(row.UpdatedAt).UTC()}
	}
	return entries, nil
}

func (s *Store) encrypt(value string) ([]byte, error) {
	if s.identity == nil {
		return nil, s.errIdentityMissing()
	}
	var buf bytes.Buffer
	out, err := age.Encrypt(&buf, s.identity.Recipient())
	if err != nil {
		return nil, err
	}
	if _, err := io.WriteString(out, value); err != nil {
		return nil, err
	}
	if err := out.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (s *Store) decrypt(ciphertext []byte) (string, error) {
	if s.identity == nil {
		return "", s.errIdentityMissing()
	}
	plain, err := age.Decrypt(bytes.NewReader(ciphertext), s.identity)
	if err != nil {
		return "", fmt.Errorf("decrypt vault: %w", err)
	}
	value, err := io.ReadAll(plain)
	if err != nil {
		return "", fmt.Errorf("decrypt vault: %w", err)
	}
	return string(value), nil
}

// readIdentity wraps os.ErrNotExist when the file is missing.
func (s *Store) readIdentity() (*age.X25519Identity, error) {
	text, err := os.ReadFile(filepath.Join(s.dir, "identity.txt")) //nolint:gosec // Fixed identity path.
	if err != nil {
		return nil, err
	}
	identity, err := age.ParseX25519Identity(strings.TrimSpace(string(text)))
	if err != nil {
		return nil, errors.New("invalid vault identity")
	}
	return identity, nil
}

// createIdentity writes through a temp file and a rename, so a crash never leaves a partial key.
func (s *Store) createIdentity() (*age.X25519Identity, error) {
	//nolint:staticcheck // SA1019: identity.txt and existing vaults use X25519. A hybrid post-quantum key needs a separate migration.
	identity, err := age.GenerateX25519Identity()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return nil, err
	}
	file, err := os.CreateTemp(s.dir, ".vault-*") // CreateTemp makes mode 0600.
	if err != nil {
		return nil, err
	}
	defer os.Remove(file.Name())
	_, err = io.WriteString(file, identity.String()+"\n")
	if err := errors.Join(err, file.Close()); err != nil {
		return nil, err
	}
	if err := os.Rename(file.Name(), filepath.Join(s.dir, "identity.txt")); err != nil {
		return nil, err
	}
	return identity, nil
}

func (s *Store) errIdentityMissing() error {
	return fmt.Errorf("vault identity is missing: restore %s from the backup that matches this database", filepath.Join(s.dir, "identity.txt"))
}

type Snapshot struct {
	values map[string]entry
	list   []Metadata
	all    []Metadata
	mask   *strings.Replacer
}

func snapshot(wide, narrow map[string]entry) Snapshot {
	values := maps.Clone(wide)
	maps.Copy(values, narrow)
	names := slices.Sorted(maps.Keys(values))
	list := make([]Metadata, 0, len(names))
	for _, name := range names {
		scope := "dex"
		if _, ok := narrow[name]; ok {
			scope = "agent"
		}
		list = append(list, Metadata{Name: name, Scope: scope, UpdatedAt: values[name].UpdatedAt})
	}
	// Match the longest value first when one value is a prefix of another.
	slices.SortStableFunc(names, func(a, b string) int { return cmp.Compare(len(values[b].Value), len(values[a].Value)) })
	pairs := []string{}
	for _, name := range names {
		if value := values[name].Value; utf8.RuneCountInString(value) >= 8 {
			pairs = append(pairs, value, "[vault:"+name+"]")
		}
	}
	all := make([]Metadata, 0, len(wide)+len(narrow))
	for _, name := range slices.Sorted(maps.Keys(wide)) {
		all = append(all, Metadata{Name: name, Scope: "dex", UpdatedAt: wide[name].UpdatedAt})
	}
	for _, name := range slices.Sorted(maps.Keys(narrow)) {
		all = append(all, Metadata{Name: name, Scope: "agent", UpdatedAt: narrow[name].UpdatedAt})
	}
	var mask *strings.Replacer
	if len(pairs) != 0 {
		mask = strings.NewReplacer(pairs...)
	}
	return Snapshot{values: values, list: list, all: all, mask: mask}
}

func (s Snapshot) List() []Metadata {
	if s.list == nil {
		return []Metadata{}
	}
	return slices.Clone(s.list)
}

// All lists both levels, including values that the bot level overrides.
func (s Snapshot) All() []Metadata { return slices.Clone(s.all) }

// ContainsValue also checks short values that are too common for log masking.
func (s Snapshot) ContainsValue(text string) bool {
	for _, entry := range s.values {
		if entry.Value != "" && strings.Contains(text, entry.Value) {
			return true
		}
	}
	return false
}

func (s Snapshot) HasMask() bool { return s.mask != nil }

func (s Snapshot) Mask(text string) string {
	if s.mask == nil {
		return text
	}
	return s.mask.Replace(text)
}

// CommandEnv resolves explicit variables and gives them priority over bulk vault injection.
func (s Snapshot) CommandEnv(env map[string]string, all bool) (map[string]string, error) {
	resolved, err := s.Resolve(env, false)
	if err != nil || !all || len(s.values) == 0 {
		return resolved, err
	}
	vars := make(map[string]string, len(s.values)+len(resolved))
	for name, e := range s.values {
		vars[name] = e.Value
	}
	maps.Copy(vars, resolved)
	return vars, nil
}

func (s Snapshot) Resolve(env map[string]string, interpolate bool) (map[string]string, error) {
	lookup := func(name string) (string, error) {
		e, ok := s.values[name]
		if !ok {
			return "", &MissingError{Name: name}
		}
		return e.Value, nil
	}
	resolved := maps.Clone(env)
	for key, text := range env {
		if name, ok := strings.CutPrefix(text, "vault:"); ok {
			value, err := lookup(name)
			if err != nil {
				return nil, err
			}
			resolved[key] = value
		} else if interpolate {
			var err error
			resolved[key] = inlineRef.ReplaceAllStringFunc(text, func(ref string) string {
				if err != nil {
					return ""
				}
				var value string
				value, err = lookup(ref[len("${vault:") : len(ref)-1])
				return value
			})
			if err != nil {
				return nil, err
			}
		}
	}
	return resolved, nil
}
