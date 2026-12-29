package engine

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"uuid"

	"github.com/vaayne/dex/internal/db/sqlc"
)

// MCPStore owns control-host MCP declarations and their reload revisions.
type MCPStore struct {
	account    string
	transport  *http.Client
	db         *sql.DB
	mu         sync.Mutex
	revisions  map[string]uint64
	oauthLocks [64]sync.Mutex
}

func NewMCPStore(db *sql.DB) *MCPStore {
	return &MCPStore{db: db, revisions: make(map[string]uint64)}
}

// NewAccountMCPStore limits configuration reads and writes to one account.
func NewAccountMCPStore(db *sql.DB, user string, fixture http.RoundTripper) *MCPStore {
	s := NewMCPStore(db)
	s.account = user
	s.transport = &http.Client{Transport: accountMCPTransport{store: s}, CheckRedirect: mcpOAuthNoRedirect}
	if fixture != nil {
		s.transport = &http.Client{Transport: fixture, CheckRedirect: mcpOAuthNoRedirect}
	}
	return s
}

// Host-local MCP endpoints are available only while the acting account is an
// admin. Validate each dial path, including OAuth discovery and token refresh.
type accountMCPTransport struct {
	store *MCPStore
}

func (t accountMCPTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	_, err := sqlc.New(t.store.db).AccountAdminEpoch(req.Context(), t.store.account)
	switch {
	case err == nil:
		return mcpOAuthDirect.Transport.RoundTrip(req)
	case errors.Is(err, sql.ErrNoRows):
		return mcpOAuthPublic.Transport.RoundTrip(req)
	default:
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, err
	}
}

func (s *MCPStore) isAdmin(ctx context.Context) bool {
	if s == nil || s.account == "" {
		return true
	}
	_, err := sqlc.New(s.db).AccountAdminEpoch(ctx, s.account)
	return err == nil
}

func (s *MCPStore) scopeID(runtime string) string {
	if s.account == "" || s.account == "owner" {
		return runtime
	}
	return "account:" + s.account + ":" + runtime
}

func (s *MCPStore) access(ctx context.Context, q *sqlc.Queries, runtime string) (string, error) {
	if s.account == "" {
		return "", nil
	}
	if runtime == "" {
		epoch, err := q.PersonalMCPAccess(ctx, s.account)
		return fmt.Sprint(epoch), err
	}
	return q.AccountBotAccess(ctx, sqlc.AccountBotAccessParams{UserID: s.account, RuntimeID: runtime})
}

func (s *MCPStore) AccountAccess(ctx context.Context, runtime string) (string, error) {
	return s.access(ctx, sqlc.New(s.db), runtime)
}

func (s *MCPStore) stamp(botID string) string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return fmt.Sprintf("|mcp:%d:%d|", s.revisions[""], s.revisions[botID])
}

func (s *MCPStore) list(ctx context.Context, botID string) ([]serverEntry, error) {
	if s == nil {
		return nil, nil
	}
	rows, err := sqlc.New(s.db).ListScopedMCPServers(ctx, sqlc.ListScopedMCPServersParams{SharedScope: s.scopeID(""), BotScope: s.scopeID(botID)})
	if err != nil {
		return nil, err
	}
	servers := make([]serverEntry, 0, len(rows))
	positions := make(map[string]int, len(rows))
	for _, row := range rows {
		var c serverConfig
		if err := json.Unmarshal([]byte(row.Config), &c); err != nil {
			return nil, &privateError{message: "invalid stored MCP declaration", cause: err}
		}
		pos, override := positions[row.Name]
		info := McpServerInfo{Name: row.Name, Scope: "dex", Overrides: override, State: "idle", Tools: []string{}, VaultReferences: listMCPVaultReferences(c)}
		if row.BotID != s.scopeID("") {
			info.Scope = "agent"
		}
		switch {
		case c.Type == "http":
			info.Transport = "http"
		case c.Command != "":
			info.Transport = "stdio"
		}
		if c.Disabled {
			info.State = "disabled"
		}
		entry := serverEntry{info: info, config: c, scopeID: row.BotID, account: s}
		if info.Scope == "agent" {
			entry.runtime = botID
		}
		if override {
			servers[pos] = entry
		} else {
			positions[row.Name] = len(servers)
			servers = append(servers, entry)
		}
	}
	return servers, nil
}

func (s *MCPStore) get(ctx context.Context, botID, name string) (serverConfig, error) {
	return getMCPConfig(ctx, sqlc.New(s.db), s.scopeID(botID), name)
}

func getMCPConfig(ctx context.Context, q *sqlc.Queries, botID, name string) (serverConfig, error) {
	var c serverConfig
	raw, err := q.GetMCPServer(ctx, sqlc.GetMCPServerParams{BotID: botID, Name: name})
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		return c, &privateError{message: "invalid stored MCP declaration", cause: err}
	}
	return c, nil
}

func (s *MCPStore) set(ctx context.Context, botID, name string, c serverConfig) error {
	return s.write(ctx, botID, name, c, false)
}

// write saves one declaration. In create mode it keeps every stored declaration: a declaration
// with this name at this level, or at the Dex level, fails with ErrMCPServerExists. The store
// mutex orders the check and the insert against every other write.
func (s *MCPStore) write(ctx context.Context, botID, name string, c serverConfig, create bool) error {
	if !serverName.MatchString(name) || (!c.Disabled && ((c.Type == "http" && c.URL == "") || (c.Type != "http" && (c.Command == "" || c.Type != "" && c.Type != "stdio")))) {
		return fmt.Errorf("%w: invalid MCP server declaration", ErrInvalidInput)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := sqlc.New(tx)
	if s.account != "" {
		if !s.isAdmin(ctx) && c.Type != "http" && (!c.Disabled || c.Type != "" || c.Command != "") {
			return fmt.Errorf("%w: account MCP servers require remote HTTP", ErrInvalidInput)
		}
		if err := q.LockBotWriter(ctx); err != nil {
			return err
		}
		if _, err := s.access(ctx, q, botID); err != nil {
			return err
		}
	} else if botID != "" {
		if err := q.LockBotWriter(ctx); err != nil {
			return err
		}
		exists, err := q.BotExists(ctx, botID)
		if err != nil {
			return err
		}
		if !exists {
			return sql.ErrNoRows
		}
	}
	previous, err := getMCPConfig(ctx, q, s.scopeID(botID), name)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if create {
		if err == nil {
			return ErrMCPServerExists
		}
		if botID != "" {
			if _, err := getMCPConfig(ctx, q, s.scopeID(""), name); !errors.Is(err, sql.ErrNoRows) {
				if err == nil {
					return ErrMCPServerExists
				}
				return err
			}
		}
	}
	if strings.HasSuffix(c.URL, "?"+hiddenMCPValue) {
		base, query, found := strings.Cut(previous.URL, "?")
		if !found || c.URL != base+"?"+hiddenMCPValue {
			return fmt.Errorf("%w: no stored query for this URL", ErrInvalidInput)
		}
		c.URL = base + "?" + query
	}
	if s.account != "" && previous.URL != "" && previous.URL != c.URL {
		for _, value := range c.Headers {
			if value == hiddenMCPValue {
				return fmt.Errorf("%w: reselect credentials when changing an MCP endpoint", ErrInvalidInput)
			}
		}
	}
	if err := keepMCPValues(c.Env, previous.Env); err != nil {
		return err
	}
	if err := keepMCPValues(c.Headers, previous.Headers); err != nil {
		return err
	}
	if err := validateMCPOAuth(c); err != nil {
		return err
	}
	c.OAuthID = ""
	if c.OAuth != nil {
		if previous.OAuth != nil && *previous.OAuth == *c.OAuth && previous.URL == c.URL {
			c.OAuthID = previous.OAuthID
		}
		if c.OAuthID == "" {
			c.OAuthID = uuid.NewV4().String()
		}
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return &privateError{message: "cannot encode MCP declaration", cause: err}
	}
	if err := q.SetMCPServer(ctx, sqlc.SetMCPServerParams{BotID: s.scopeID(botID), Name: name, Config: string(raw)}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.revisions[botID]++
	return nil
}

func (s *MCPStore) remove(ctx context.Context, botID, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := sqlc.New(s.db)
	if s.account != "" {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		q = q.WithTx(tx)
		if err := q.LockBotWriter(ctx); err != nil {
			return err
		}
		if _, err := s.access(ctx, q, botID); err != nil {
			return err
		}
		if err := s.removeConfig(ctx, q, botID, name); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	} else if err := s.removeConfig(ctx, q, botID, name); err != nil {
		return err
	}
	s.revisions[botID]++
	return nil
}

func (s *MCPStore) removeConfig(ctx context.Context, q *sqlc.Queries, botID, name string) error {
	count, err := q.RemoveMCPServer(ctx, sqlc.RemoveMCPServerParams{BotID: s.scopeID(botID), Name: name})
	if err == nil && count == 0 {
		return sql.ErrNoRows
	}
	return err
}

// ErrMCPServerExists means that a create request would replace or mask a stored declaration.
var ErrMCPServerExists = errors.New("an MCP server with this name exists for this bot or for Dex")

// MCPServerInput is a remote Streamable HTTP declaration that the owner adds from the web UI.
// Header secrets must use vault references. The JSON tags match the McpServerInput schema.
type MCPServerInput struct {
	Name    string            `json:"name"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers,omitempty"`
	OAuth   *MCPOAuthInput    `json:"oauth,omitzero"`
}

// MCPOAuthInput selects browser authorization. ClientSecret is a vault:NAME reference.
type MCPOAuthInput struct {
	ClientID     string `json:"clientId,omitempty"`
	ClientSecret string `json:"clientSecret,omitempty"`
	Scope        string `json:"scope,omitempty"`
}

// UnmarshalJSON refuses unknown members, also inside OAuth. A dropped field could
// save a connection without the authentication that the caller asked for.
func (in *MCPServerInput) UnmarshalJSON(data []byte) error {
	type plain MCPServerInput
	return json.Unmarshal(data, (*plain)(in), json.RejectUnknownMembers(true))
}

// MCPOAuthUpdateInput updates browser authorization settings for an HTTP MCP server.
type MCPOAuthUpdateInput struct {
	ClientID                string `json:"clientId,omitempty"`
	ClientSecret            string `json:"clientSecret,omitempty"`
	Scope                   string `json:"scope,omitempty"`
	TokenEndpointAuthMethod string `json:"tokenEndpointAuthMethod,omitempty"`
}

// MCPServerUpdateInput updates an existing MCP declaration. The server decodes it strictly.
type MCPServerUpdateInput struct {
	Type     string               `json:"type,omitempty"`
	URL      string               `json:"url,omitempty"`
	Headers  map[string]string    `json:"headers,omitempty"`
	OAuth    *MCPOAuthUpdateInput `json:"oauth,omitzero"`
	Command  string               `json:"command,omitempty"`
	Args     []string             `json:"args,omitempty"`
	Cwd      string               `json:"cwd,omitempty"`
	Env      map[string]string    `json:"env,omitempty"`
	Disabled *bool                `json:"disabled,omitempty"`
}

// UnmarshalJSON refuses unknown members, also inside OAuth.
func (in *MCPServerUpdateInput) UnmarshalJSON(data []byte) error {
	type plain MCPServerUpdateInput
	return json.Unmarshal(data, (*plain)(in), json.RejectUnknownMembers(true))
}

// MCPOAuthDetail is the redacted OAuth configuration of a stored MCP declaration.
type MCPOAuthDetail struct {
	ClientID                string `json:"clientId,omitempty"`
	ClientSecret            string `json:"clientSecret,omitempty"`
	Scope                   string `json:"scope,omitempty"`
	TokenEndpointAuthMethod string `json:"tokenEndpointAuthMethod,omitempty"`
}

// MCPServerDetail is the redacted detail view of one MCP server declaration.
type MCPServerDetail struct {
	Name        string            `json:"name"`
	Scope       string            `json:"scope"`
	Overrides   bool              `json:"overrides"`
	HasShared   bool              `json:"hasShared"`
	Transport   string            `json:"transport,omitempty"`
	State       string            `json:"state"`
	Disabled    bool              `json:"disabled"`
	Tools       []string          `json:"tools"`
	OAuthStatus string            `json:"oauthStatus,omitempty"`
	Error       string            `json:"error,omitempty"`
	URL         string            `json:"url,omitempty"`
	Command     string            `json:"command,omitempty"`
	Args        []string          `json:"args,omitempty"`
	Cwd         string            `json:"cwd,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	Env         map[string]string `json:"env,omitempty"`
	OAuth       *MCPOAuthDetail   `json:"oauth,omitzero"`
}

func (a *Bots) mcpDetailFromEntry(ctx context.Context, botID string, entry serverEntry, hasShared bool) MCPServerDetail {
	redacted := redactMCPConfig(entry.config)
	detail := MCPServerDetail{
		Name:        entry.info.Name,
		Scope:       entry.info.Scope,
		Overrides:   entry.info.Overrides,
		HasShared:   hasShared,
		Transport:   entry.info.Transport,
		State:       entry.info.State,
		Disabled:    entry.config.Disabled,
		Tools:       []string{},
		OAuthStatus: entry.oauthStatus(ctx, a.vault),
		URL:         redacted.URL,
		Command:     redacted.Command,
		Cwd:         redacted.Cwd,
	}
	if len(redacted.Args) > 0 {
		detail.Args = slices.Clone(redacted.Args)
	}
	if len(redacted.Headers) > 0 {
		detail.Headers = redacted.Headers
	}
	if len(redacted.Env) > 0 {
		detail.Env = redacted.Env
	}
	if redacted.OAuth != nil {
		detail.OAuth = &MCPOAuthDetail{
			ClientID:                redacted.OAuth.ClientID,
			ClientSecret:            redacted.OAuth.ClientSecret,
			Scope:                   redacted.OAuth.Scope,
			TokenEndpointAuthMethod: redacted.OAuth.TokenEndpointAuthMethod,
		}
	}
	if entry.config.incompleteOAuth() {
		detail.Error = errMCPIncompleteOAuth.Error()
	}
	if botID != "" && !entry.config.Disabled {
		a.mu.Lock()
		resource := a.resources[botID]
		a.mu.Unlock()
		if resource != nil {
			for _, live := range resource.loaded.serverInfo() {
				if live.Name == entry.info.Name && live.Scope == entry.info.Scope {
					detail.State = live.State
					detail.Tools = slices.Clone(live.Tools)
					if detail.Tools == nil {
						detail.Tools = []string{}
					}
					if live.Error != "" {
						detail.Error = live.Error
					}
					break
				}
			}
		}
	}
	return detail
}

// GetSharedMCPServer returns the redacted Dex-level MCP declaration.
func (a *Bots) GetSharedMCPServer(ctx context.Context, name string) (MCPServerDetail, error) {
	if !serverName.MatchString(name) {
		return MCPServerDetail{}, ErrInvalidInput
	}
	store := a.config.MCPServers
	if store == nil {
		return MCPServerDetail{}, sql.ErrNoRows
	}
	entries, err := store.list(ctx, "")
	if err != nil {
		return MCPServerDetail{}, err
	}
	for _, entry := range entries {
		if entry.info.Name == name {
			return a.mcpDetailFromEntry(ctx, "", entry, true), nil
		}
	}
	return MCPServerDetail{}, sql.ErrNoRows
}

// GetBotMCPServer returns the effective MCP declaration for one Bot plus live state when open.
func (a *Bots) GetBotMCPServer(ctx context.Context, botID, name string) (MCPServerDetail, error) {
	if !botIDPattern.MatchString(botID) || !serverName.MatchString(name) {
		return MCPServerDetail{}, ErrInvalidInput
	}
	store := a.config.MCPServers
	if store == nil {
		return MCPServerDetail{}, sql.ErrNoRows
	}
	entries, err := store.list(ctx, botID)
	if err != nil {
		return MCPServerDetail{}, err
	}
	_, sharedErr := store.get(ctx, "", name)
	if sharedErr != nil && !errors.Is(sharedErr, sql.ErrNoRows) {
		return MCPServerDetail{}, sharedErr
	}
	hasShared := sharedErr == nil
	for _, entry := range entries {
		if entry.info.Name == name {
			return a.mcpDetailFromEntry(ctx, botID, entry, hasShared), nil
		}
	}
	return MCPServerDetail{}, sql.ErrNoRows
}

// UpdateSharedMCPServer replaces an existing Dex-level MCP declaration.
func (a *Bots) UpdateSharedMCPServer(ctx context.Context, name string, in MCPServerUpdateInput) (MCPServerDetail, error) {
	if !serverName.MatchString(name) {
		return MCPServerDetail{}, ErrInvalidInput
	}
	if err := a.updateMCPServer(ctx, "", "dex", name, in); err != nil {
		return MCPServerDetail{}, err
	}
	return a.GetSharedMCPServer(ctx, name)
}

// UpdateBotMCPServer replaces a Bot-level MCP declaration or creates a Bot override for a shared server.
func (a *Bots) UpdateBotMCPServer(ctx context.Context, botID, name string, in MCPServerUpdateInput) (MCPServerDetail, error) {
	if !botIDPattern.MatchString(botID) || !serverName.MatchString(name) {
		return MCPServerDetail{}, ErrInvalidInput
	}
	if err := a.updateMCPServer(ctx, botID, "agent", name, in); err != nil {
		return MCPServerDetail{}, err
	}
	return a.GetBotMCPServer(ctx, botID, name)
}

func (a *Bots) updateMCPServer(ctx context.Context, botID, scope, name string, in MCPServerUpdateInput) error {
	store := a.config.MCPServers
	if store == nil {
		return ErrInvalidInput
	}
	if store.account != "" && !store.isAdmin(ctx) && ((in.Type != "" && in.Type != "http") || in.Command != "" || in.Cwd != "" || len(in.Args) != 0 || len(in.Env) != 0) {
		return fmt.Errorf("%w: account MCP servers require remote HTTP", ErrInvalidInput)
	}
	previous, err := store.get(ctx, botID, name)
	hasPrevious := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if !hasPrevious {
		if botID == "" {
			return sql.ErrNoRows
		}
		// Allow editing a shared server at the Bot level to create an explicit Bot override.
		shared, sharedErr := store.get(ctx, "", name)
		if sharedErr != nil {
			return sharedErr
		}
		previous = shared
	}
	transport := cmp.Or(in.Type, previous.Type)
	if transport == "" {
		switch {
		case in.URL != "" || previous.URL != "":
			transport = "http"
		case in.Command != "" || previous.Command != "":
			transport = "stdio"
		}
	}
	disabled := previous.Disabled
	if in.Disabled != nil {
		disabled = *in.Disabled
	}
	var next serverConfig
	next.Disabled = disabled
	switch transport {
	case "http":
		next.Type = "http"
		next.URL = strings.TrimSpace(in.URL)
		if !disabled || next.URL != "" {
			if strings.HasSuffix(next.URL, "?"+hiddenMCPValue) {
				if !hasPrevious {
					return fmt.Errorf("%w: enter the full server URL for a new Bot override", ErrInvalidInput)
				}
			} else if err := ValidateRemoteMCPURL(next.URL); err != nil {
				return err
			}
		}
		if in.OAuth != nil {
			if len(in.Headers) > 0 {
				return fmt.Errorf("%w: use static headers or OAuth, not both", ErrInvalidInput)
			}
			clientSecret := in.OAuth.ClientSecret
			if clientSecret == hiddenMCPValue {
				if !hasPrevious || previous.OAuth == nil || previous.OAuth.ClientSecret == "" || (store.account != "" && previous.URL != next.URL) {
					return fmt.Errorf("%w: no stored OAuth client secret to keep", ErrInvalidInput)
				}
				clientSecret = previous.OAuth.ClientSecret
			}
			next.OAuth = &mcpOAuthConfig{
				ClientID:                in.OAuth.ClientID,
				ClientSecret:            clientSecret,
				Scope:                   in.OAuth.Scope,
				TokenEndpointAuthMethod: in.OAuth.TokenEndpointAuthMethod,
			}
		}
		if len(in.Headers) > 0 {
			if err := validateWebMCPHeadersUpdate(in.Headers); err != nil {
				return err
			}
			next.Headers = maps.Clone(in.Headers)
		}
	case "stdio":
		if in.OAuth != nil || len(in.Headers) > 0 {
			return fmt.Errorf("%w: stdio servers do not accept HTTP headers or OAuth", ErrInvalidInput)
		}
		next.Type = "stdio"
		next.Command = strings.TrimSpace(in.Command)
		if !disabled && next.Command == "" {
			return fmt.Errorf("%w: stdio command is required", ErrInvalidInput)
		}
		if len(in.Args) > 0 {
			next.Args = slices.Clone(in.Args)
		}
		next.Cwd = strings.TrimSpace(in.Cwd)
		if len(in.Env) > 0 {
			next.Env = maps.Clone(in.Env)
		}
	default:
		if !disabled {
			return fmt.Errorf("%w: invalid MCP server transport", ErrInvalidInput)
		}
	}
	if err := store.write(ctx, botID, name, next, false); err != nil {
		return err
	}
	a.markExtensionChange(botID, scope, "MCP server update")
	return nil
}

// SetSharedMCPServerEnabled toggles the disabled flag of a Dex-level declaration.
func (a *Bots) SetSharedMCPServerEnabled(ctx context.Context, name string, enabled bool) (MCPServerDetail, error) {
	if !serverName.MatchString(name) {
		return MCPServerDetail{}, ErrInvalidInput
	}
	store := a.config.MCPServers
	if store == nil {
		return MCPServerDetail{}, sql.ErrNoRows
	}
	cfg, err := store.get(ctx, "", name)
	if err != nil {
		return MCPServerDetail{}, err
	}
	cfg.Disabled = !enabled
	if err := store.write(ctx, "", name, cfg, false); err != nil {
		return MCPServerDetail{}, err
	}
	a.markExtensionChange("", "dex", "MCP server toggle")
	return a.GetSharedMCPServer(ctx, name)
}

// SetBotMCPServerEnabled toggles an MCP server for one Bot, creating or removing
// a disable-only override when toggling an inherited shared server.
func (a *Bots) SetBotMCPServerEnabled(ctx context.Context, botID, name string, enabled bool) (MCPServerDetail, error) {
	if !botIDPattern.MatchString(botID) || !serverName.MatchString(name) {
		return MCPServerDetail{}, ErrInvalidInput
	}
	store := a.config.MCPServers
	if store == nil {
		return MCPServerDetail{}, sql.ErrNoRows
	}
	botCfg, botErr := store.get(ctx, botID, name)
	if botErr != nil && !errors.Is(botErr, sql.ErrNoRows) {
		return MCPServerDetail{}, botErr
	}
	sharedCfg, sharedErr := store.get(ctx, "", name)
	if sharedErr != nil && !errors.Is(sharedErr, sql.ErrNoRows) {
		return MCPServerDetail{}, sharedErr
	}
	switch {
	case botErr == nil:
		disableOnly := botCfg.Disabled && botCfg.URL == "" && botCfg.Command == ""
		if disableOnly {
			if !enabled {
				return a.GetBotMCPServer(ctx, botID, name)
			}
			if sharedErr != nil {
				return MCPServerDetail{}, fmt.Errorf("%w: this server has no URL or command to enable", ErrInvalidInput)
			}
			if err := store.remove(ctx, botID, name); err != nil {
				return MCPServerDetail{}, err
			}
		} else {
			botCfg.Disabled = !enabled
			if err := store.write(ctx, botID, name, botCfg, false); err != nil {
				return MCPServerDetail{}, err
			}
		}
	case sharedErr == nil:
		switch {
		case !enabled:
			if err := store.write(ctx, botID, name, serverConfig{Disabled: true}, false); err != nil {
				return MCPServerDetail{}, err
			}
		case sharedCfg.Disabled:
			return MCPServerDetail{}, fmt.Errorf("%w: this shared server is disabled globally; enable it in global Integrations or create a Bot override", ErrInvalidInput)
		default:
			return a.GetBotMCPServer(ctx, botID, name)
		}
	default:
		return MCPServerDetail{}, sql.ErrNoRows
	}
	a.markExtensionChange(botID, "agent", "MCP server toggle")
	return a.GetBotMCPServer(ctx, botID, name)
}

// DeleteSharedMCPServer removes a Dex-level MCP declaration.
func (a *Bots) DeleteSharedMCPServer(ctx context.Context, name string) error {
	if !serverName.MatchString(name) {
		return ErrInvalidInput
	}
	store := a.config.MCPServers
	if store == nil {
		return sql.ErrNoRows
	}
	if err := store.remove(ctx, "", name); err != nil {
		return err
	}
	a.markExtensionChange("", "dex", "MCP server remove")
	return nil
}

// DeleteBotMCPServer removes a Bot-level MCP declaration, uncovering any shared server with the same name.
func (a *Bots) DeleteBotMCPServer(ctx context.Context, botID, name string) error {
	if !botIDPattern.MatchString(botID) || !serverName.MatchString(name) {
		return ErrInvalidInput
	}
	store := a.config.MCPServers
	if store == nil {
		return sql.ErrNoRows
	}
	if err := store.remove(ctx, botID, name); err != nil {
		return err
	}
	a.markExtensionChange(botID, "agent", "MCP server remove")
	return nil
}

// CreateMCPServer adds a Bot-level declaration and never replaces or masks a stored one.
// It does not contact the server. The bot reloads when it is idle.
func (a *Bots) CreateMCPServer(ctx context.Context, botID string, in MCPServerInput) error {
	if !botIDPattern.MatchString(botID) {
		return ErrInvalidInput
	}
	return a.createMCPServer(ctx, botID, "agent", in)
}

// CreateSharedMCPServer adds a Dex-level declaration without replacing a Bot override.
func (a *Bots) CreateSharedMCPServer(ctx context.Context, in MCPServerInput) error {
	return a.createMCPServer(ctx, "", "dex", in)
}

func (a *Bots) createMCPServer(ctx context.Context, botID, scope string, in MCPServerInput) error {
	store := a.config.MCPServers
	if store == nil {
		return ErrInvalidInput
	}
	if err := ValidateRemoteMCPURL(in.URL); err != nil {
		return err
	}
	c := serverConfig{Type: "http", URL: in.URL}
	if in.OAuth != nil {
		if in.Headers != nil {
			return fmt.Errorf("%w: use static headers or OAuth, not both", ErrInvalidInput)
		}
		c.OAuth = &mcpOAuthConfig{ClientID: in.OAuth.ClientID, ClientSecret: in.OAuth.ClientSecret, Scope: in.OAuth.Scope}
	}
	if err := validateWebMCPHeaders(in.Headers); err != nil {
		return err
	}
	c.Headers = in.Headers
	if err := store.write(ctx, botID, in.Name, c, true); err != nil {
		return err
	}
	a.markExtensionChange(botID, scope, "MCP server create")
	return nil
}

// ValidateRemoteMCPURL applies the URL rules for Web MCP declarations.
func ValidateRemoteMCPURL(raw string) error {
	u, err := mcpOAuthURL(raw)
	if err != nil || u.RawQuery != "" || u.ForceQuery || strings.ContainsAny(raw, "?#") {
		return fmt.Errorf("%w: use an HTTPS URL, or HTTP on loopback, without user information, a query, or a fragment", ErrInvalidInput)
	}
	return nil
}

var mcpHeaderName = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]+$")

// Common credential header names require references. For other names, only the
// caller knows if a value is secret.
func validateWebMCPHeaders(headers map[string]string) error {
	return validateWebMCPHeadersMode(headers, false)
}

func validateWebMCPHeadersUpdate(headers map[string]string) error {
	return validateWebMCPHeadersMode(headers, true)
}

func validateWebMCPHeadersMode(headers map[string]string, allowHidden bool) error {
	seen := make(map[string]bool, len(headers))
	for key, value := range headers {
		name := strings.ToLower(key)
		if !mcpHeaderName.MatchString(key) || seen[name] || strings.IndexFunc(value, func(r rune) bool {
			return r < ' ' && r != '\t' || r == 0x7f
		}) >= 0 {
			return fmt.Errorf("%w: use valid HTTP headers with distinct names", ErrInvalidInput)
		}
		seen[name] = true
		switch name {
		case "authorization", "proxy-authorization", "cookie", "x-api-key", "api-key":
			if allowHidden && value == hiddenMCPValue {
				continue
			}
			if !mcpVaultReference.MatchString(value) {
				return fmt.Errorf("%w: credential headers require a vault reference", ErrInvalidInput)
			}
		}
	}
	return nil
}

const hiddenMCPValue = "[hidden]"

var errMCPIncompleteOAuth = errors.New("this MCP declaration has an OAuth identity but no OAuth settings, so dex does not connect it; ask the owner for the intended settings and replace the declaration with mcp_server_set")

// incompleteOAuth reports a stored declaration whose OAuth settings are
// missing next to its OAuth identity, such as a row from an older writer.
// Dex must not connect it as plain HTTP or infer OAuth settings or a grant.
func (c serverConfig) incompleteOAuth() bool { return c.OAuth == nil && c.OAuthID != "" }

var mcpOAuthSecret = regexp.MustCompile(`^vault:[A-Za-z_][A-Za-z0-9_]*$`)

var mcpVaultReference = regexp.MustCompile(`^vault:[A-Za-z_][A-Za-z0-9_]*$|\$\{vault:[A-Za-z_][A-Za-z0-9_]*\}`)

type mcpVaultReferences struct {
	Env     map[string]string `json:"env,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

func listMCPVaultReferences(c serverConfig) *mcpVaultReferences {
	references := func(values map[string]string) map[string]string {
		out := map[string]string{}
		for key, value := range values {
			if mcpVaultReference.MatchString(value) {
				out[key] = value
			}
		}
		return out
	}
	env, headers := references(c.Env), references(c.Headers)
	if len(env)+len(headers) == 0 {
		return nil
	}
	return &mcpVaultReferences{Env: env, Headers: headers}
}

func redactMCPConfig(c serverConfig) serverConfig {
	c.OAuthID = ""
	if c.OAuth != nil && c.OAuth.ClientSecret != "" && !mcpOAuthSecret.MatchString(c.OAuth.ClientSecret) {
		redacted := *c.OAuth
		redacted.ClientSecret = hiddenMCPValue
		c.OAuth = &redacted
	}
	if c.Args == nil {
		c.Args = []string{}
	}
	c.Env = redactMCPValues(c.Env)
	c.Headers = redactMCPValues(c.Headers)
	if base, _, ok := strings.Cut(c.URL, "?"); ok {
		c.URL = base + "?" + hiddenMCPValue
	}
	return c
}

func redactMCPValues(values map[string]string) map[string]string {
	out := make(map[string]string, len(values))
	for key, value := range values {
		out[key] = hiddenMCPValue
		if mcpVaultReference.MatchString(value) {
			out[key] = value
		}
	}
	return out
}

func keepMCPValues(values, stored map[string]string) error {
	for key, value := range values {
		if value == hiddenMCPValue {
			previous, ok := stored[key]
			if !ok {
				return fmt.Errorf("%w: no stored value to keep", ErrInvalidInput)
			}
			values[key] = previous
		}
	}
	return nil
}
