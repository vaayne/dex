package ai

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
)

type CredentialType string

const CredentialAPIKey CredentialType = "api_key"

type Credential struct {
	ProviderID string
	Type       CredentialType
	Key        string
	Env        map[string]string
}
type InMemoryCredentialStore struct {
	mu     sync.Mutex
	values map[string]Credential
}

func NewInMemoryCredentialStore() *InMemoryCredentialStore {
	return &InMemoryCredentialStore{values: make(map[string]Credential)}
}
func (s *InMemoryCredentialStore) Get(ctx context.Context, id string) (*Credential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	v, ok := s.values[id]
	if !ok {
		return nil, nil
	}
	return &v, nil
}
func (s *InMemoryCredentialStore) List(ctx context.Context) ([]Credential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := make([]Credential, 0, len(s.values))
	for _, v := range s.values {
		out = append(out, v)
	}
	slices.SortFunc(out, func(a, b Credential) int { return strings.Compare(a.ProviderID, b.ProviderID) })
	return out, nil
}
func (s *InMemoryCredentialStore) Delete(ctx context.Context, id string) error {
	_, err := s.Modify(ctx, id, func(*Credential) (*Credential, error) { return nil, nil })
	return err
}
func (s *InMemoryCredentialStore) Modify(ctx context.Context, id string, change func(*Credential) (*Credential, error)) (*Credential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var old *Credential
	if v, ok := s.values[id]; ok {
		old = &v
	}
	next, err := change(old)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if next == nil {
		delete(s.values, id)
		return nil, nil
	}
	value := *next
	value.ProviderID = id
	s.values[id] = value
	return &value, nil
}

type AuthContext struct {
	Env        func(string) (string, bool)
	FileExists func(string) bool
}
type ModelAuth struct {
	APIKey  string
	Headers ProviderHeaders
	BaseURL string
}
type AuthResult struct {
	Auth   ModelAuth
	Source string
	Env    map[string]string
}
type APIKeyAuthInput struct {
	Credential *Credential
	Env        func(string) (string, bool)
}
type APIKeyAuth struct {
	Name    string
	Resolve func(context.Context, APIKeyAuthInput) (*AuthResult, error)
}
type ProviderAuth struct{ APIKey *APIKeyAuth }

func (m *Models) CheckAuth(ctx context.Context, id string) (*AuthResult, error) {
	return m.GetAuth(ctx, id)
}
func (m *Models) GetAuth(ctx context.Context, id string) (*AuthResult, error) {
	p := m.GetProvider(id)
	if p == nil {
		return nil, fmt.Errorf("unknown provider %q", id)
	}
	return m.resolveAuth(ctx, p)
}
func (m *Models) resolveAuth(ctx context.Context, p *ModelsProvider) (*AuthResult, error) {
	if p.Auth.APIKey == nil || p.Auth.APIKey.Resolve == nil {
		return nil, nil
	}
	credential, err := m.credentials.Get(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	env := os.LookupEnv
	if m.auth != nil && m.auth.Env != nil {
		env = m.auth.Env
	}
	return p.Auth.APIKey.Resolve(ctx, APIKeyAuthInput{Credential: credential, Env: env})
}
