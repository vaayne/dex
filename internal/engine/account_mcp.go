package engine

import (
	"cmp"
	"context"
	"net/http"
	"reflect"
	"slices"
	"strings"

	"github.com/vaayne/dex/harness/durable"
	durableenv "github.com/vaayne/dex/harness/env"

	"github.com/vaayne/dex/internal/vault"
)

type mcpHTTPClient interface {
	Do(*http.Request) (*http.Response, error)
}

type accountMCPFetch struct {
	client   mcpHTTPClient
	endpoint string
	check    func(context.Context) error
	access   mcpGrantAccess
}

func (f accountMCPFetch) Do(req *http.Request) (*http.Response, error) {
	target, err := mcpOAuthURL(f.endpoint)
	if err != nil || !mcpSameOrigin(req.URL, target) ||
		cmp.Or(req.URL.EscapedPath(), "/") != cmp.Or(target.EscapedPath(), "/") ||
		req.URL.RawQuery != target.RawQuery {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, ErrInvalidInput
	}
	if err := f.check(req.Context()); err != nil {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, err
	}
	return f.client.Do(req.WithContext(context.WithValue(req.Context(), mcpGrantAccessKey{}, f.access)))
}

func (a *botExtensions) accountMCPGuard(ctx context.Context, original serverEntry) (func(context.Context) error, mcpGrantAccess, error) {
	version, err := a.mcp.AccountAccess(ctx, a.botID)
	if err != nil {
		return nil, mcpGrantAccess{}, err
	}
	return func(ctx context.Context) error {
		current, err := a.mcp.AccountAccess(ctx, a.botID)
		if err != nil || current != version {
			return errChatGrant
		}
		entries, err := a.mcp.list(ctx, a.botID)
		if err != nil {
			return errChatGrant
		}
		for _, entry := range entries {
			if entry.info.Name == original.info.Name && entry.scopeID == original.scopeID && reflect.DeepEqual(entry.config, original.config) {
				return nil
			}
		}
		return errChatGrant
	}, mcpGrantAccess{runtime: a.botID, version: version}, nil
}

func (a *botExtensions) accountMCPHeaders(ctx context.Context, entry serverEntry, headers map[string]string) (map[string]string, error) {
	resolve := func(key string) (string, error) {
		if entry.scopeID == "" {
			return a.vault.Exact(ctx, "", key)
		}
		return a.vault.ExactWorkspace(ctx, entry.secretWorkspace(), key)
	}
	for name, value := range headers {
		if key, ok := strings.CutPrefix(value, "vault:"); ok {
			secret, err := resolve(key)
			if err != nil {
				return nil, err
			}
			headers[name] = secret
		} else if mcpVaultReference.MatchString(value) {
			var resolveErr error
			expanded := mcpVaultReference.ReplaceAllStringFunc(value, func(match string) string {
				if resolveErr != nil {
					return match
				}
				key := strings.TrimSuffix(strings.TrimPrefix(match, "${vault:"), "}")
				secret, err := resolve(key)
				if err != nil {
					resolveErr = err
					return match
				}
				return secret
			})
			if resolveErr != nil {
				return nil, resolveErr
			}
			headers[name] = expanded
		}
	}
	return headers, nil
}

func mcpHeaderMask(config, resolved map[string]string) func(string) string {
	var values []string
	for name, raw := range config {
		value := resolved[name]
		if !strings.HasPrefix(raw, "vault:") || value == "" {
			continue
		}
		values = append(values, value)
		if scheme, credential, ok := strings.Cut(value, " "); ok &&
			(strings.EqualFold(scheme, "Bearer") || strings.EqualFold(scheme, "Basic")) && credential != "" {
			values = append(values, credential)
		}
	}
	if len(values) == 0 {
		return nil
	}
	slices.SortFunc(values, func(a, b string) int { return len(b) - len(a) })
	var pairs []string
	for _, value := range values {
		pairs = append(pairs, value, "[hidden]")
	}
	return strings.NewReplacer(pairs...).Replace
}

func (a *Bots) loadAccountMCP(ctx context.Context, runtime string) (*loadedExtensions, error) {
	files := a.files(runtime, nil)
	files.accountCheck = func(ctx context.Context, api durable.ToolExecutionAPI) error {
		call, err := accountToolContext(ctx, api, runtime, false)
		if err != nil {
			return err
		}
		if call.AccountGrant == "" || a.config.ChatClient(ctx, runtime, call.AccountModel, call.AccountGrant) == nil {
			return errChatGrant
		}
		return nil
	}
	loaded := &loadedExtensions{Extension: &Extension{Name: "account-mcp"}, stamp: files.mcp.stamp(runtime)}
	guide := extensionGuide(files.levels, "")
	loaded.Extension.Sections = []*durable.PromptSection{
		{Key: "extension-guide", Render: func(context.Context, durable.PromptInput) (*string, error) { return new(guide), nil }},
		{Key: "skills", Render: func(renderCtx context.Context, input durable.PromptInput) (*string, error) {
			if !a.hostExec {
				skills, _ := files.managedSkills()
				return skillsText(mergeManagedSkills(skills)), nil
			}
			target := files
			if bound, ok := input.Env.(*sessionPromptEnv); ok && bound.files != nil {
				target = bound.files
			}
			cwd := target.workspace
			if input.Env != nil {
				cwd = input.Env.Cwd()
			}
			synced := target.trySyncSkills(renderCtx, input.Env, true)
			errs := []string{}
			return skillsText(target.skillsContext(renderCtx, input.Env, cwd, &errs, synced)), nil
		}},
	}
	var secrets vault.Snapshot
	if a.config.AccountVaultSnapshot != nil {
		var err error
		secrets, err = a.config.AccountVaultSnapshot(ctx, runtime)
		if err != nil {
			return nil, err
		}
	}
	loaded.Vault = secrets
	if files.mcp == nil {
		return loaded, nil
	}
	scan, err := files.accountMCPScan(ctx)
	if err != nil {
		return nil, err
	}
	loaded.Servers = scan.info.Servers
	return files.loadMCP(ctx, scan, loaded, secrets)
}

func (a *botExtensions) accountMCPScan(ctx context.Context) (extensionScan, error) {
	out := extensionScan{info: ExtensionInfo{Servers: []McpServerInfo{}}}
	entries, err := a.mcp.list(ctx, a.botID)
	if err != nil {
		return out, err
	}
	for _, entry := range entries {
		entry.info.OAuth = entry.oauthStatus(ctx, a.vault)
		out.servers = append(out.servers, entry)
		out.info.Servers = append(out.info.Servers, entry.info)
	}
	return out, nil
}

type promptCwdEnv struct {
	durableenv.ExecutionEnv
	cwd string
}

func (e *promptCwdEnv) Cwd() string                   { return e.cwd }
func (e *promptCwdEnv) Cleanup(context.Context) error { return nil }
