package settings

import (
	"encoding/json/v2"
	"fmt"
	"regexp"
	"strings"

	"github.com/vaayne/dex/internal/engine"
)

var connectionPart = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*$`)

func decodeConnection(raw string) engine.ProviderConnection {
	var connection engine.ProviderConnection
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &connection)
	}
	return connection
}

// Materialize the address once, before persisting it and comparing credentials.
func configureConnection(p *Provider) error {
	c := p.Connection
	for _, part := range []string{c.Region, c.Deployment, c.APIVersion, c.AccountID, c.GatewayID, c.Resource} {
		if part != "" && !connectionPart.MatchString(part) {
			return fmt.Errorf("%w: connection parameters must contain only letters, digits, periods, underscores or hyphens", ErrInvalid)
		}
	}
	switch p.API {
	case "azure-openai":
		if c.Deployment == "" || c.APIVersion == "" {
			return fmt.Errorf("%w: enter the Azure deployment and API version", ErrInvalid)
		}
		if p.BaseURL == "" && c.Resource != "" {
			p.BaseURL = "https://" + c.Resource + ".openai.azure.com"
		}
	case "bedrock-converse-stream":
		if c.Region == "" {
			return fmt.Errorf("%w: enter the AWS region", ErrInvalid)
		}
		if p.BaseURL == "" {
			p.BaseURL = "https://bedrock-runtime." + c.Region + ".amazonaws.com"
		}
	}
	switch p.DirectoryID {
	case "cloudflare-workers-ai", "cloudflare-ai-gateway":
		if strings.Contains(p.BaseURL, "{CLOUDFLARE_") || p.BaseURL == "" {
			if c.AccountID == "" {
				return fmt.Errorf("%w: enter the Cloudflare account ID", ErrInvalid)
			}
			switch {
			case p.DirectoryID == "cloudflare-ai-gateway":
				if c.GatewayID == "" {
					return fmt.Errorf("%w: enter the Cloudflare gateway ID", ErrInvalid)
				}
				p.BaseURL = "https://gateway.ai.cloudflare.com/v1/" + c.AccountID + "/" + c.GatewayID + "/compat"
			case p.BaseURL == "":
				p.BaseURL = "https://api.cloudflare.com/client/v4/accounts/" + c.AccountID + "/ai/v1"
			default:
				p.BaseURL = strings.NewReplacer("${CLOUDFLARE_ACCOUNT_ID}", c.AccountID, "{CLOUDFLARE_ACCOUNT_ID}", c.AccountID).Replace(p.BaseURL)
			}
		}
	}
	return checkBaseURL(p.BaseURL)
}
