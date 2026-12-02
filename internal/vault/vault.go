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
	"sync"
	"time"
	"unicode/utf8"

	"filippo.io/age"

	"github.com/recally-io/dex/internal/db/sqlc"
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
type Store struct {
	conn *sql.DB
	q    *sqlc.Queries
	dir  string

	mu       sync.Mutex // guards identity creation and the cached identity
	identity *age.X25519Identity
}

func New(conn *sql.DB, dataDir string) *Store {
	return &Store{conn: conn, q: sqlc.New(conn), dir: filepath.Join(dataDir, "vault")}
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
		owner = botID
	}
	return s.edit(ctx, scope, owner, name, value, true)
}

func (s *Store) edit(ctx context.Context, kind, owner, name string, value *string, bump bool) error {
	var ciphertext []byte
	if value != nil {
		var err error
		if ciphertext, err = s.encrypt(ctx, *value); err != nil {
			return err
		}
	}
	return s.inTx(ctx, func(q *sqlc.Queries) error {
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

// Credentials reads the selected control-service credentials from one snapshot.
func (s *Store) Credentials(ctx context.Context, names []string) (map[string]*string, error) {
	entries, err := s.read(ctx, s.q, kindCredential, "")
	if err != nil {
		return nil, err
	}
	values := make(map[string]*string, len(names))
	for _, name := range names {
		if entry, ok := entries[name]; ok {
			values[name] = new(entry.Value)
		} else {
			values[name] = nil
		}
	}
	return values, nil
}

// EditCredential changes a control-service credential outside the tool vault scopes.
func (s *Store) EditCredential(ctx context.Context, name string, value *string) error {
	return s.edit(ctx, kindCredential, "", name, value, false)
}

// CredentialChanges holds encrypted credential writes. Prepare them before a transaction opens,
// because encryption can create the identity file. Apply them with the transaction's queries.
type CredentialChanges struct {
	puts    map[string][]byte
	deletes []string
	at      int64
}

// PrepareCredentials encrypts the new values. A nil value deletes the credential.
func (s *Store) PrepareCredentials(ctx context.Context, changes map[string]*string) (CredentialChanges, error) {
	c := CredentialChanges{puts: map[string][]byte{}, at: time.Now().UnixMilli()}
	for name, value := range changes {
		if value == nil {
			c.deletes = append(c.deletes, name)
			continue
		}
		ciphertext, err := s.encrypt(ctx, *value)
		if err != nil {
			return CredentialChanges{}, err
		}
		c.puts[name] = ciphertext
	}
	return c, nil
}

// Apply writes the changes through q, usually inside the caller's transaction.
func (c CredentialChanges) Apply(ctx context.Context, q *sqlc.Queries) error {
	for name, ciphertext := range c.puts {
		if err := q.VaultUpsertEntry(ctx, sqlc.VaultUpsertEntryParams{Kind: kindCredential, Name: name, Ciphertext: ciphertext, UpdatedAt: c.at}); err != nil {
			return err
		}
	}
	for _, name := range c.deletes {
		if _, err := q.VaultDeleteEntry(ctx, sqlc.VaultDeleteEntryParams{Kind: kindCredential, Name: name}); err != nil {
			return err
		}
	}
	return nil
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

// EditCredentials changes a set of control-service credentials in one transaction.
func (s *Store) EditCredentials(ctx context.Context, changes map[string]*string) error {
	prepared, err := s.PrepareCredentials(ctx, changes)
	if err != nil {
		return err
	}
	return s.inTx(ctx, func(q *sqlc.Queries) error { return prepared.Apply(ctx, q) })
}

// MCPGrant stores credentials apart from the user vault and its reference resolver.
func (s *Store) MCPGrant(ctx context.Context, key [32]byte) (string, error) {
	return s.get(ctx, kindMCP, "", hex.EncodeToString(key[:]))
}

func (s *Store) SaveMCPGrant(ctx context.Context, key [32]byte, value string) error {
	return s.edit(ctx, kindMCP, "", hex.EncodeToString(key[:]), &value, false)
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
	return s.decrypt(ctx, row.Ciphertext)
}

func (s *Store) read(ctx context.Context, q *sqlc.Queries, kind, owner string) (map[string]entry, error) {
	rows, err := q.VaultListEntries(ctx, sqlc.VaultListEntriesParams{Kind: kind, Owner: owner})
	if err != nil {
		return nil, err
	}
	entries := make(map[string]entry, len(rows))
	for _, row := range rows {
		value, err := s.decrypt(ctx, row.Ciphertext)
		if err != nil {
			return nil, err
		}
		entries[row.Name] = entry{Value: value, UpdatedAt: time.UnixMilli(row.UpdatedAt).UTC()}
	}
	return entries, nil
}

func (s *Store) encrypt(ctx context.Context, value string) ([]byte, error) {
	identity, err := s.loadIdentity(ctx, true)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	out, err := age.Encrypt(&buf, identity.Recipient())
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

func (s *Store) decrypt(ctx context.Context, ciphertext []byte) (string, error) {
	identity, err := s.loadIdentity(ctx, false)
	if err != nil {
		return "", err
	}
	plain, err := age.Decrypt(bytes.NewReader(ciphertext), identity)
	if err != nil {
		return "", fmt.Errorf("decrypt vault: %w", err)
	}
	value, err := io.ReadAll(plain)
	if err != nil {
		return "", fmt.Errorf("decrypt vault: %w", err)
	}
	return string(value), nil
}

// loadIdentity returns the cached identity. With create set, it generates a key only when no
// encrypted value exists, so a copy of the data never gets a replacement key.
func (s *Store) loadIdentity(ctx context.Context, create bool) (*age.X25519Identity, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.identity != nil {
		return s.identity, nil
	}
	identity, err := s.readIdentity()
	if err == nil {
		s.identity = identity
		return identity, nil
	}
	if !errors.Is(err, os.ErrNotExist) || !create {
		if errors.Is(err, os.ErrNotExist) {
			return nil, s.errIdentityMissing()
		}
		return nil, err
	}
	if err := s.requireNoEncryptedValues(ctx); err != nil {
		// Another Store may have created the key and a value after the first read.
		if identity, rerr := s.readIdentity(); rerr == nil {
			s.identity = identity
			return identity, nil
		}
		return nil, err
	}
	identity, err = age.GenerateX25519Identity()
	if err != nil {
		return nil, err
	}
	err = writeTempFile(filepath.Join(s.dir, "identity.txt"), func(w io.Writer) error {
		_, err := io.WriteString(w, identity.String()+"\n")
		return err
	}, os.Link)
	if errors.Is(err, os.ErrExist) {
		// Another process won the race. Use its key.
		identity, err = s.readIdentity()
	}
	if err != nil {
		return nil, err
	}
	s.identity = identity
	return identity, nil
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

func (s *Store) requireNoEncryptedValues(ctx context.Context) error {
	count, err := s.q.VaultCountEntries(ctx)
	if err != nil {
		return err
	}
	legacy, _, err := s.legacyFiles()
	if err != nil {
		return err
	}
	if count != 0 || len(legacy) != 0 {
		return s.errIdentityMissing()
	}
	return nil
}

func (s *Store) errIdentityMissing() error {
	return fmt.Errorf("vault identity is missing: restore %s from the backup that matches this database", filepath.Join(s.dir, "identity.txt"))
}

func writeTempFile(path string, write func(io.Writer) error, publish func(string, string) error) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".vault-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if err := errors.Join(write(file), file.Close()); err != nil {
		return err
	}
	return publish(file.Name(), path)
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

func (s Snapshot) HasMask() bool { return s.mask != nil }

func (s Snapshot) Mask(text string) string {
	if s.mask == nil {
		return text
	}
	return s.mask.Replace(text)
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
