package ai

import (
	"cmp"
	"errors"
	"net/url"
	"regexp"
	"strings"
)

const (
	APIAuto     = "auto"
	APIExplicit = "explicit"
)

// ConnectionField describes a non-secret parameter. Address fields are required
// only when the caller asks the provider to construct a base URL.
type ConnectionField struct {
	Key          string `json:"key"`
	Label        string `json:"label"`
	Required     bool   `json:"required,omitempty"`
	Address      bool   `json:"address,omitempty"`
	DefaultValue string `json:"defaultValue,omitempty"`
}

type ProviderProtocol struct {
	Name              string            `json:"name"`
	Discovery         bool              `json:"discovery"`
	Default           bool              `json:"default,omitempty"`
	RequiresKey       bool              `json:"requiresKey,omitempty"`
	Example           string            `json:"example,omitempty"`
	Hint              string            `json:"hint,omitempty"`
	KeyLabel          string            `json:"keyLabel,omitempty"`
	AccessKeyLabel    string            `json:"accessKeyLabel,omitempty"`
	SessionTokenLabel string            `json:"sessionTokenLabel,omitempty"`
	Fields            []ConnectionField `json:"fields,omitempty"`
}

// Protocols returns the supported HTTP protocols and their connection forms.
func Protocols() map[string]ProviderProtocol {
	const awsAccessKeyLabel = "AWS secret access key"
	const awsSessionLabel = "AWS session token"
	const awsKeyLabel = "AWS bearer token"
	return map[string]ProviderProtocol{
		string(APIGoogleGenerativeAI): {Name: "Google Generative AI", RequiresKey: true, Example: googleBaseURL, Hint: "Gemini API. Enter model IDs manually or use the directory."},
		string(APIOpenAICompletions):  {Name: "OpenAI Session Completions", Discovery: true, Default: true, Example: "http://127.0.0.1:1234/v1", Hint: "Session Completions. Works with local servers such as LM Studio or Ollama."},
		string(APIOpenAIResponses):    {Name: "OpenAI Responses", Discovery: true, Example: "https://api.openai.com/v1", Hint: "OpenAI Responses API."},
		string(APIAnthropicMessages):  {Name: "Anthropic Messages", Discovery: true, Example: "https://api.anthropic.com", Hint: "Anthropic Messages API."},
		string(APIAzureOpenAI): {Name: "Azure OpenAI", RequiresKey: true, Fields: []ConnectionField{
			{Key: "resource", Label: "Azure resource", Address: true},
			{Key: "deployment", Label: "Deployment", Required: true},
			{Key: "apiVersion", Label: "API version", Required: true},
		}},
		string(APIBedrockConverseStream): {Name: "Amazon Bedrock", RequiresKey: true, KeyLabel: awsKeyLabel, AccessKeyLabel: awsAccessKeyLabel, SessionTokenLabel: awsSessionLabel, Fields: []ConnectionField{
			{Key: "region", Label: "AWS region", Required: true, Address: true, DefaultValue: "us-east-1"},
			{Key: "accessKeyId", Label: "Access key ID (optional)"},
		}},
	}
}

func directoryFields(id string) []ConnectionField {
	account := ConnectionField{Key: "accountId", Label: "Cloudflare account ID", Address: true}
	switch id {
	case "cloudflare-workers-ai":
		return []ConnectionField{account}
	case "cloudflare-ai-gateway":
		return []ConnectionField{account, {Key: "gatewayId", Label: "Cloudflare gateway ID", Address: true}}
	}
	return nil
}

// ProviderConfig binds a local instance ID to a stable directory identity.
// An empty APIMode keeps historical fixed protocols and legacy routes intact.
type ProviderConfig struct {
	// MediaRevision identifies the current host grant. Never send it to the provider.
	MediaRevision                      string `json:"-"`
	ID, Name, DirectoryID, LegacyRoute string
	API                                API
	APIMode, BaseURL                   string
	Connection                         ProviderConnection
	APIKey                             string `json:"-"`
	SessionToken                       string `json:"-"`
	Models                             []string
	ModelConfigs                       map[string]ModelConfig
}

// SetupAPI identifies incomplete migrated endpoints that need connection fields.
func (p ProviderConfig) SetupAPI() API {
	if p.LegacyRoute == "azure" && p.BaseURL == "" {
		return APIAzureOpenAI
	}
	if strings.Contains(p.BaseURL, "{CLOUDFLARE_") {
		return APIOpenAICompletions
	}
	return ""
}

func (p ProviderConfig) SupportsSpeech() bool { return p.supportsOpenAIMedia() }

func (p ProviderConfig) supportsOpenAIMedia() bool {
	return p.BaseURL != "" && p.LegacyRoute == "" && p.DirectoryID != "cloudflare-ai-gateway" && (p.API == APIOpenAICompletions || p.API == APIOpenAIResponses)
}

func (p ProviderConfig) ValidateCredentials() error {
	if (p.DirectoryID != "" || Protocols()[string(p.API)].RequiresKey) && p.APIKey == "" {
		return errors.New("enter an API key")
	}
	if p.SessionToken != "" && (p.API != APIBedrockConverseStream || p.Connection.AccessKeyID == "") {
		return errors.New("a session token requires Bedrock access keys")
	}
	return nil
}

func (p ProviderConfig) auth() *AuthResult {
	auth := &AuthResult{APIKey: cmp.Or(p.APIKey, "none"), Source: "settings"}
	if p.API == APIBedrockConverseStream {
		auth.Env = map[string]string{"AWS_REGION": p.Connection.Region}
		if p.Connection.AccessKeyID != "" {
			auth.APIKey = ""
			auth.Env["AWS_ACCESS_KEY_ID"] = p.Connection.AccessKeyID
			auth.Env["AWS_SECRET_ACCESS_KEY"] = p.APIKey
			auth.Env["AWS_SESSION_TOKEN"] = p.SessionToken
		}
	}
	return auth
}

// ProviderConnection contains the non-secret settings for a provider connection.
type ProviderConnection struct {
	Region      string `json:"region,omitempty"`
	AccessKeyID string `json:"accessKeyId,omitempty"`
	Deployment  string `json:"deployment,omitempty"`
	APIVersion  string `json:"apiVersion,omitempty"`
	AccountID   string `json:"accountId,omitempty"`
	GatewayID   string `json:"gatewayId,omitempty"`
	Resource    string `json:"resource,omitempty"`
}

var connectionPart = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*$`)

// ValidateBaseURL accepts an absolute http or https URL without user info, so the API key is the
// only credential and the URL can appear in logs.
func ValidateBaseURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || strings.ContainsAny(raw, "{}#") {
		return errors.New("the base URL must be an http or https URL without a user name, for example http://127.0.0.1:3425/v1")
	}
	return nil
}

// Materialize the address once, before persisting it and comparing credentials.
func (p ProviderConfig) Endpoint() (string, error) {
	c := p.Connection
	for _, part := range []string{c.Region, c.Deployment, c.APIVersion, c.AccountID, c.GatewayID, c.Resource} {
		if part != "" && !connectionPart.MatchString(part) {
			return "", errors.New("connection parameters must contain only letters, digits, periods, underscores or hyphens")
		}
	}
	switch p.API {
	case APIOpenAICompletions, APIOpenAIResponses, APIAnthropicMessages, APIGoogleGenerativeAI:
		// The caller or directory supplies the address.
	case APIAzureOpenAI:
		if c.Deployment == "" || c.APIVersion == "" {
			return "", errors.New("enter the Azure deployment and API version")
		}
		if p.BaseURL == "" && c.Resource != "" {
			p.BaseURL = "https://" + c.Resource + ".openai.azure.com"
		}
	case APIBedrockConverseStream:
		if c.Region == "" {
			return "", errors.New("enter the AWS region")
		}
		if p.BaseURL == "" {
			p.BaseURL = "https://bedrock-runtime." + c.Region + ".amazonaws.com"
		}
	}
	switch p.DirectoryID {
	case "cloudflare-workers-ai", "cloudflare-ai-gateway":
		if strings.Contains(p.BaseURL, "{CLOUDFLARE_") || p.BaseURL == "" {
			if c.AccountID == "" {
				return "", errors.New("enter the Cloudflare account ID")
			}
			switch {
			case p.DirectoryID == "cloudflare-ai-gateway":
				if c.GatewayID == "" {
					return "", errors.New("enter the Cloudflare gateway ID")
				}
				p.BaseURL = "https://gateway.ai.cloudflare.com/v1/" + c.AccountID + "/" + c.GatewayID + "/compat"
			case p.BaseURL == "":
				p.BaseURL = "https://api.cloudflare.com/client/v4/accounts/" + c.AccountID + "/ai/v1"
			default:
				p.BaseURL = strings.NewReplacer("${CLOUDFLARE_ACCOUNT_ID}", c.AccountID, "{CLOUDFLARE_ACCOUNT_ID}", c.AccountID).Replace(p.BaseURL)
			}
		}
	}
	return p.BaseURL, ValidateBaseURL(p.BaseURL)
}

// ConnectionFields exposes the non-secret connection parameters for partial updates.
func (c *ProviderConnection) ConnectionFields() map[string]*string {
	return map[string]*string{"region": &c.Region, "accessKeyId": &c.AccessKeyID, "deployment": &c.Deployment,
		"apiVersion": &c.APIVersion, "accountId": &c.AccountID, "gatewayId": &c.GatewayID, "resource": &c.Resource}
}

// SelectProtocol resolves a new selection. The host skips this step when a
// saved connection has not changed, including records without an origin.
func (entry CatalogProvider) SelectProtocol(api, mode string) (string, string, error) {
	if mode == "" {
		mode = APIAuto
		if api != "" && api != entry.API {
			mode = APIExplicit
		}
	}
	switch mode {
	case APIAuto:
		if entry.API == "" || api != "" && api != entry.API {
			return "", "", errors.New("auto requires the directory protocol")
		}
		api = entry.API
	case APIExplicit:
		if api == "" {
			return "", "", errors.New("select a protocol")
		}
	default:
		return "", "", errors.New("invalid protocol mode")
	}
	return api, mode, nil
}
