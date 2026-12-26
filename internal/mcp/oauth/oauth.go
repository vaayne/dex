// Package oauth implements the MCP authorization flows used by Dex.
package oauth

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/vaayne/dex/internal/mcp"
	"golang.org/x/oauth2"
)

type URL struct {
	value *url.URL
	Query string
}

func (u URL) Href() string {
	if u.value == nil {
		return ""
	}
	return u.value.String()
}

func (u URL) WithQuery(query string) URL {
	v := u.value.Clone()
	v.RawQuery = query
	return URL{value: v, Query: query}
}

func parseURL(raw string) (URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return URL{}, errors.New("invalid OAuth URL")
	}
	return URL{value: u, Query: u.RawQuery}, nil
}

type ProtectedResourceMetadata struct {
	Resource             string   `json:"resource"`
	AuthorizationServers []string `json:"authorization_servers,omitempty"`
	ScopesSupported      []string `json:"scopes_supported,omitempty"`
}

type AuthorizationServerMetadata struct {
	Issuer                                     string         `json:"issuer"`
	AuthorizationEndpoint                      string         `json:"authorization_endpoint"`
	TokenEndpoint                              string         `json:"token_endpoint"`
	RegistrationEndpoint                       string         `json:"registration_endpoint,omitempty"`
	ResponseTypesSupported                     []string       `json:"response_types_supported"`
	TokenEndpointAuthMethodsSupported          []string       `json:"token_endpoint_auth_methods_supported,omitzero"`
	CodeChallengeMethodsSupported              []string       `json:"code_challenge_methods_supported,omitzero"`
	ClientIDMetadataDocumentSupported          *bool          `json:"client_id_metadata_document_supported,omitempty"`
	AuthorizationResponseIssParameterSupported *bool          `json:"authorization_response_iss_parameter_supported,omitempty"`
	Extra                                      map[string]any `json:",unknown"`
}

type ClientMetadata struct {
	ClientName              string   `json:"client_name,omitempty"`
	RedirectURIs            []string `json:"redirect_uris,omitempty"`
	ResponseTypes           []string `json:"response_types,omitempty"`
	GrantTypes              []string `json:"grant_types,omitempty"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method,omitempty"`
	Scope                   string   `json:"scope,omitempty"`
	ApplicationType         string   `json:"application_type,omitempty"`
}

type ClientInformation struct {
	ClientID              string   `json:"client_id"`
	ClientSecret          string   `json:"client_secret,omitempty"`
	ClientIDIssuedAt      *float64 `json:"client_id_issued_at,omitempty"`
	ClientSecretExpiresAt *float64 `json:"client_secret_expires_at,omitempty"`
	ClientMetadata
	Extra map[string]any `json:",unknown"`
}

type Tokens struct {
	AccessToken  string   `json:"access_token"`
	TokenType    string   `json:"token_type"`
	ExpiresIn    *float64 `json:"expires_in,omitempty"`
	Scope        string   `json:"scope,omitempty"`
	RefreshToken string   `json:"refresh_token,omitempty"`
	IDToken      string   `json:"id_token,omitempty"`
}

type Error struct {
	Code    string `json:"error"`
	Message string `json:"error_description,omitempty"`
}

func (e *Error) Error() string { return "OAuth error: " + e.Code }

type Challenge struct {
	ResourceMetadataURL *URL
	Scope, Error        string
}

var bearer = regexp.MustCompile(`(?i)(?:^|,)\s*Bearer(?:\s+|$)`)
var authParam = regexp.MustCompile(`^\s*([a-zA-Z_][a-zA-Z_0-9-]*)\s*=\s*(?:"((?:[^"\\]|\\.)*)"|([^\s,]+))\s*(?:,|$)`)
var quotedEscape = regexp.MustCompile(`\\(.)`)

func ParseWWWAuthenticate(header string) Challenge {
	at := bearer.FindStringIndex(header)
	var challenge Challenge
	if at == nil {
		return challenge
	}
	for rest := header[at[1]:]; rest != ""; {
		param := authParam.FindStringSubmatch(rest)
		if param == nil {
			break
		}
		value := cmp.Or(quotedEscape.ReplaceAllString(param[2], "$1"), param[3])
		switch strings.ToLower(param[1]) {
		case "resource_metadata":
			if u, err := parseURL(value); err == nil {
				challenge.ResourceMetadataURL = &u
			}
		case "scope":
			challenge.Scope = value
		case "error":
			challenge.Error = value
		}
		rest = rest[len(param[0]):]
	}
	return challenge
}

func StepUpScope(current, requested string) string {
	return strings.Join(slices.Compact(slices.Sorted(strings.FieldsSeq(current+" "+requested))), " ")
}

type DiscoveryOptions struct {
	ResourceMetadataURL string
	Fetch               mcp.Fetcher
}

func metadataURL(u *url.URL, path string) string {
	return (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: path}).String()
}

func DiscoverProtectedResourceMetadata(ctx context.Context, server string, options DiscoveryOptions) (*ProtectedResourceMetadata, error) {
	u, err := parseURL(server)
	if err != nil {
		return nil, err
	}
	path := strings.TrimSuffix(u.value.Path, "/")
	const prefix = "/.well-known/oauth-protected-resource"
	endpoint := cmp.Or(options.ResourceMetadataURL, metadataURL(u.value, prefix+path))
	var result ProtectedResourceMetadata
	status, err := requestJSON(ctx, options.Fetch, http.MethodGet, endpoint, "", nil, nil, &result)
	if err != nil && options.ResourceMetadataURL == "" && path != "" && discoveryMiss(status) {
		_, err = requestJSON(ctx, options.Fetch, http.MethodGet, metadataURL(u.value, prefix), "", nil, nil, &result)
	}
	if err != nil {
		return nil, err
	}
	if _, err := parseURL(result.Resource); err != nil {
		return nil, err
	}
	return &result, nil
}

func DiscoverAuthorizationServerMetadata(ctx context.Context, issuer string, options DiscoveryOptions) (*AuthorizationServerMetadata, error) {
	u, err := parseURL(issuer)
	if err != nil {
		return nil, err
	}
	path := strings.TrimSuffix(u.value.Path, "/")
	paths := []string{"/.well-known/oauth-authorization-server" + path, "/.well-known/openid-configuration" + path}
	if path != "" {
		paths = append(paths, path+"/.well-known/openid-configuration")
	}
	for _, path := range paths {
		var result AuthorizationServerMetadata
		status, err := requestJSON(ctx, options.Fetch, http.MethodGet, metadataURL(u.value, path), "", nil, nil, &result)
		if discoveryMiss(status) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if result.Issuer != issuer {
			return nil, errors.New("authorization server metadata issuer mismatch")
		}
		return &result, nil
	}
	return nil, nil
}

func discoveryMiss(status int) bool {
	return status >= 400 && status < 500
}

func SelectResource(server string, metadata *ProtectedResourceMetadata) (string, error) {
	if metadata == nil {
		return "", nil
	}
	a, err := parseURL(server)
	if err != nil {
		return "", err
	}
	b, err := parseURL(metadata.Resource)
	if err != nil {
		return "", err
	}
	if !strings.EqualFold(a.value.Hostname(), b.value.Hostname()) || a.value.Scheme != b.value.Scheme ||
		port(a.value) != port(b.value) || !strings.HasPrefix(pathPrefix(a.value), pathPrefix(b.value)) {
		return "", errors.New("protected resource does not match the MCP server")
	}
	return metadata.Resource, nil
}

func pathPrefix(u *url.URL) string { return strings.TrimSuffix(u.EscapedPath(), "/") + "/" }

func port(u *url.URL) string {
	if u.Scheme == "https" {
		return cmp.Or(u.Port(), "443")
	}
	return cmp.Or(u.Port(), "80")
}

type StartAuthorizationOptions struct {
	Metadata                            *AuthorizationServerMetadata
	ClientInformation                   ClientInformation
	RedirectURL, Scope, State, Resource string
}

func StartAuthorization(issuer string, options StartAuthorizationOptions) (URL, string, error) {
	endpoint := strings.TrimRight(issuer, "/") + "/authorize"
	if options.Metadata != nil {
		if !slices.Contains(options.Metadata.ResponseTypesSupported, "code") ||
			(options.Metadata.CodeChallengeMethodsSupported != nil && !slices.Contains(options.Metadata.CodeChallengeMethodsSupported, "S256")) {
			return URL{}, "", errors.New("authorization server does not support authorization codes with PKCE S256")
		}
		endpoint = options.Metadata.AuthorizationEndpoint
	}
	u, err := parseURL(endpoint)
	if err != nil {
		return URL{}, "", err
	}
	params, err := url.ParseQuery(u.Query)
	if err != nil {
		return URL{}, "", err
	}
	verifier := oauth2.GenerateVerifier()
	params.Set("response_type", "code")
	params.Set("client_id", options.ClientInformation.ClientID)
	params.Set("redirect_uri", options.RedirectURL)
	params.Set("code_challenge", oauth2.S256ChallengeFromVerifier(verifier))
	params.Set("code_challenge_method", "S256")
	for key, value := range map[string]string{"scope": options.Scope, "state": options.State, "resource": options.Resource} {
		if value != "" {
			params.Set(key, value)
		}
	}
	return u.WithQuery(params.Encode()), verifier, nil
}

type RegisterClientOptions struct {
	Metadata       *AuthorizationServerMetadata
	ClientMetadata ClientMetadata
	Scope          string
	Fetch          mcp.Fetcher
}

func RegisterClient(ctx context.Context, issuer string, options RegisterClientOptions) (*ClientInformation, error) {
	endpoint := strings.TrimRight(issuer, "/") + "/register"
	if options.Metadata != nil {
		endpoint = options.Metadata.RegistrationEndpoint
	}
	metadata := options.ClientMetadata
	metadata.Scope = cmp.Or(options.Scope, metadata.Scope)
	if metadata.ApplicationType == "" {
		metadata.ApplicationType = "web"
		for _, raw := range metadata.RedirectURIs {
			u, err := url.Parse(raw)
			if err == nil && (u.Scheme != "http" && u.Scheme != "https" ||
				slices.Contains([]string{"localhost", "127.0.0.1", "::1"}, u.Hostname())) {
				metadata.ApplicationType = "native"
				break
			}
		}
	}
	body, err := json.Marshal(metadata)
	if err != nil {
		return nil, err
	}
	var result ClientInformation
	if _, err := requestJSON(ctx, options.Fetch, http.MethodPost, endpoint, "application/json", body, nil, &result); err != nil {
		return nil, err
	}
	if result.ClientID == "" {
		return nil, errors.New("missing OAuth client ID")
	}
	return &result, nil
}

type TokenRequestOptions struct {
	Metadata          *AuthorizationServerMetadata
	ClientInformation ClientInformation
	Resource          string
	Fetch             mcp.Fetcher
}

type ExchangeAuthorizationCodeOptions struct {
	TokenRequestOptions
	Code, CodeVerifier, RedirectURL string
}

func ExchangeAuthorizationCode(ctx context.Context, issuer string, options ExchangeAuthorizationCodeOptions) (*Tokens, error) {
	return tokenRequest(ctx, issuer, options.TokenRequestOptions, url.Values{
		"grant_type": {"authorization_code"}, "code": {options.Code},
		"code_verifier": {options.CodeVerifier}, "redirect_uri": {options.RedirectURL},
	})
}

type RefreshAuthorizationOptions struct {
	TokenRequestOptions
	RefreshToken string
}

func RefreshAuthorization(ctx context.Context, issuer string, options RefreshAuthorizationOptions) (*Tokens, error) {
	tokens, err := tokenRequest(ctx, issuer, options.TokenRequestOptions, url.Values{
		"grant_type": {"refresh_token"}, "refresh_token": {options.RefreshToken},
	})
	if err != nil {
		return nil, err
	}
	tokens.RefreshToken = cmp.Or(tokens.RefreshToken, options.RefreshToken)
	return tokens, nil
}

func tokenRequest(ctx context.Context, issuer string, options TokenRequestOptions, params url.Values) (*Tokens, error) {
	endpoint := strings.TrimRight(issuer, "/") + "/token"
	var methods []string
	if options.Metadata != nil {
		endpoint = options.Metadata.TokenEndpoint
		methods = options.Metadata.TokenEndpointAuthMethodsSupported
	}
	if options.Resource != "" {
		params.Set("resource", options.Resource)
	}
	client := options.ClientInformation
	method := client.TokenEndpointAuthMethod
	if method == "" {
		switch {
		case client.ClientSecret == "":
			method = "none"
		case len(methods) == 0 || slices.Contains(methods, "client_secret_basic"):
			method = "client_secret_basic"
		default:
			method = "client_secret_post"
		}
	}
	var auth func(*http.Request)
	switch method {
	case "none":
		params.Set("client_id", client.ClientID)
	case "client_secret_post":
		params.Set("client_id", client.ClientID)
		params.Set("client_secret", client.ClientSecret)
	case "client_secret_basic":
		auth = func(req *http.Request) {
			req.SetBasicAuth(url.QueryEscape(client.ClientID), url.QueryEscape(client.ClientSecret))
		}
	default:
		return nil, errors.New("unsupported OAuth client authentication method")
	}
	var result Tokens
	if _, err := requestJSON(ctx, options.Fetch, http.MethodPost, endpoint, "application/x-www-form-urlencoded", []byte(params.Encode()), auth, &result); err != nil {
		return nil, err
	}
	if result.AccessToken == "" || !strings.EqualFold(result.TokenType, "Bearer") {
		return nil, errors.New("invalid OAuth bearer token response")
	}
	return &result, nil
}

func requestJSON(ctx context.Context, fetch mcp.Fetcher, method, endpoint, contentType string, data []byte, auth func(*http.Request), result any) (int, error) {
	u, err := parseURL(endpoint)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, method, u.Href(), bytes.NewReader(data))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Accept", "application/json")
	if method == http.MethodGet {
		req.Header.Set("MCP-Protocol-Version", mcp.LatestProtocolVersion)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if auth != nil {
		auth(req)
	}
	if fetch == nil {
		fetch = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	resp, err := fetch.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	code := resp.StatusCode
	const maxBody = 1 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return code, err
	}
	if len(body) > maxBody {
		return code, errors.New("OAuth response exceeds 1 MiB")
	}
	if code < 200 || code >= 300 {
		var problem Error
		if method == http.MethodPost && json.Unmarshal(body, &problem) == nil && problem.Code != "" {
			return code, &problem
		}
		return code, fmt.Errorf("OAuth endpoint answered with HTTP status %d", code)
	}
	return code, json.Unmarshal(body, result)
}
