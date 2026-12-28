package server

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/automation"
	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/channel/feishu"
	"github.com/vaayne/dex/internal/channel/pairing"
	"github.com/vaayne/dex/internal/channel/telegram"
	"github.com/vaayne/dex/internal/channel/wechat"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/event"
	"github.com/vaayne/dex/internal/pluginhost"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/session"
	"github.com/vaayne/dex/internal/vault"
)

func TestUserFindsEveryOpenAPIOperationInAccountRoutes(t *testing.T) {
	t.Parallel()
	spec, err := openapi3.NewLoader().LoadFromFile("../../api/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("testdata/account-operations.tsv")
	if err != nil {
		t.Fatal(err)
	}
	type entry struct{ pattern, access string }
	inventory := make(map[string]entry)
	counts := make(map[string]int)
	for line := range strings.SplitSeq(strings.TrimSpace(string(data)), "\n") {
		if strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) != 3 || inventory[fields[0]].pattern != "" {
			t.Fatalf("invalid account operation line %q", line)
		}
		inventory[fields[0]] = entry{fields[1], fields[2]}
		counts[fields[2]]++
	}
	for access, want := range map[string]int{"any-user": 155, "restricted": 40, "admin-only": 6, "public": 5} {
		if got := counts[access]; got != want {
			t.Errorf("%s operations: got %d, want %d", access, got, want)
		}
	}

	// Run the actual account middleware with a current Administrator credential.
	// The strict probe identifies the generated operation before its business handler runs.
	ctx, dir := t.Context(), t.TempDir()
	token, err := account.Initialize(ctx, dir, func(string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.Open(ctx, filepath.Join(dir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	claim, err := account.Create(ctx, conn, "owner", "Member", "user")
	if err != nil {
		t.Fatal(err)
	}
	memberToken, err := account.Claim(ctx, conn, claim)
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{
		AccountDB: conn, AccountChat: func(string) (*account.Chat, error) { return nil, nil },
		AccountVault: new(vault.Store), Sessions: new(session.Service),
		Automations: new(automation.Service), Events: new(event.Service), Changes: new(change.Broker),
		Pairing: new(pairing.Service), Telegram: new(telegram.SetupService),
		Feishu: new(feishu.SetupService), Wechat: new(wechat.SetupService),
		PluginHost: new(pluginhost.Service), Runners: new(runner.Runners),
	}
	h := &handler{Config: cfg}
	probe := func(_ api.StrictHandlerFunc, operation string) api.StrictHandlerFunc {
		return func(_ context.Context, w http.ResponseWriter, _ *http.Request, _ any) (any, error) {
			w.Header().Set("X-Operation", operation)
			w.WriteHeader(http.StatusNoContent)
			return nil, nil
		}
	}
	mux := http.NewServeMux()
	h.mountAccountRoutes(mux, api.NewStrictHandler(&accountHandler{handler: h}, []api.StrictMiddlewareFunc{probe}))
	routes := h.accountRoutes(mux)

	seen := make(map[string]bool)
	for path, item := range spec.Paths.Map() {
		for method, operation := range item.Operations() {
			id := operation.OperationID
			want, exists := inventory[id]
			if !exists || seen[id] || want.pattern != method+" "+path {
				t.Errorf("unclassified or mismatched operation %q for %s %s", id, method, path)
				continue
			}
			seen[id] = true
			t.Run(id, func(t *testing.T) {
				newRequest := func(credential string) *http.Request {
					return accountOperationRequest(ctx, credential, method, path, item, operation)
				}
				req := newRequest("")
				if _, pattern := mux.Handler(req); pattern != want.pattern {
					t.Fatalf("registered route %q, want %q", pattern, want.pattern)
				}
				rec := httptest.NewRecorder()
				if id == "receiveEventSubscriptionWebhook" {
					routes.ServeHTTP(rec, req)
					if rec.Code != http.StatusNotFound {
						t.Fatalf("unknown Event subscription did not reach webhook authentication: HTTP %d", rec.Code)
					}
					return
				}
				mux.ServeHTTP(rec, req)
				if op := rec.Header().Get("X-Operation"); op != strings.ToUpper(id[:1])+id[1:] {
					t.Fatalf("generated operation %q did not match %q (HTTP %d: %s)", op, id, rec.Code, rec.Body.String())
				}

				rec = httptest.NewRecorder()
				credential := token
				if want.access == "public" {
					credential = ""
				}
				routes.ServeHTTP(rec, newRequest(credential))
				switch want.access {
				case "restricted":
					reason := rec.Body.String()
					restricted := strings.Contains(reason, "host operations") ||
						strings.Contains(reason, "host plugins") ||
						strings.Contains(reason, "Telegram Manager") ||
						strings.Contains(reason, "1Password")
					if rec.Code != http.StatusForbidden || !restricted {
						t.Fatalf("expected a named account restriction, got HTTP %d: %s", rec.Code, reason)
					}
					if strings.HasPrefix(path, "/api/settings/docker-runners") &&
						!strings.Contains(reason, "Docker Runner host operations") {
						t.Fatalf("expected the Docker Runner host restriction, got %s", reason)
					}
				case "admin-only", "any-user", "public":
					if rec.Code != http.StatusNoContent || rec.Header().Get("X-Operation") == "" {
						t.Fatalf("operation did not reach its handler: HTTP %d: %s", rec.Code, rec.Body.String())
					}
					if want.access == "public" {
						return
					}
					guest := httptest.NewRecorder()
					routes.ServeHTTP(guest, newRequest(""))
					if guest.Code != http.StatusUnauthorized || guest.Header().Get("X-Operation") != "" {
						t.Fatalf("expected sign-in before dispatch: HTTP %d: %s", guest.Code, guest.Body.String())
					}
					member := httptest.NewRecorder()
					routes.ServeHTTP(member, newRequest(memberToken))
					status := http.StatusNoContent
					if want.access == "admin-only" {
						status = http.StatusForbidden
					}
					if op := member.Header().Get("X-Operation"); member.Code != status || (op != "") != (status == http.StatusNoContent) {
						t.Fatalf("member expected HTTP %d, got HTTP %d: %s", status, member.Code, member.Body.String())
					}
				default:
					t.Fatalf("unknown account access %q", want.access)
				}
			})
		}
	}
	for id := range inventory {
		if !seen[id] {
			t.Errorf("stale account operation %q", id)
		}
	}
	t.Logf("verified %d OpenAPI operations", len(seen))
	for _, contract := range []struct {
		schema     string
		properties []string
	}{
		{"TaskSummary", []string{"review", "reviewEntryId"}},
		{"TaskEntry", []string{"review", "reviewEntryId", "items"}},
		{"TaskEntryCreate", []string{"reviewEntryId", "items"}},
	} {
		ref := spec.Components.Schemas[contract.schema]
		if ref == nil || ref.Value == nil {
			t.Errorf("missing Task review schema %s", contract.schema)
			continue
		}
		for _, name := range contract.properties {
			if ref.Value.Properties[name] == nil {
				t.Errorf("missing Task review property %s.%s", contract.schema, name)
			}
		}
	}
}

var operationPathParam = regexp.MustCompile(`\{[^}]+\}`)

func accountOperationRequest(ctx context.Context, token, method, path string, item *openapi3.PathItem, operation *openapi3.Operation) *http.Request {
	values := url.Values{}
	for _, ref := range slices.Concat(item.Parameters, operation.Parameters) {
		p := ref.Value
		if p != nil && p.In == "query" && p.Required {
			value := "1"
			if p.Schema != nil && p.Schema.Value != nil && p.Schema.Value.Type != nil && p.Schema.Value.Type.Is("boolean") {
				value = "false"
			}
			values.Set(p.Name, value)
		}
	}
	path = operationPathParam.ReplaceAllString(path, "1")
	content, body := "application/json", "{}"
	switch operation.OperationID {
	case "setPreviewSettings":
		body = `{"domain":""}`
	case "setProviderGroups", "markWorkSeen":
		body = "[]"
	}
	if ref := operation.RequestBody; ref != nil && ref.Value.Content["multipart/form-data"] != nil {
		content, body = "multipart/form-data; boundary=account-operation", "--account-operation--\r\n"
	}
	r := httptest.NewRequestWithContext(ctx, method, fmt.Sprintf("%s?%s", path, values.Encode()), strings.NewReader(body))
	r.Header.Set("Content-Type", content)
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	return r
}
