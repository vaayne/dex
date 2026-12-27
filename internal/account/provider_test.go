package account

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
)

func TestUserRetriesWithCurrentGrants(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := db.Open(ctx, filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var calls, redirected atomic.Int32
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer shared-test" {
			t.Error("wrong account")
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer upstream.Close()
	replacement := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirected.Add(1)
		if r.Header.Get("Authorization") != "Bearer replacement-test" {
			t.Error("wrong replacement account")
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer replacement.Close()
	_, err = conn.ExecContext(ctx, `INSERT INTO users(id,name,role,default_bot_id,created_at) VALUES('a','A','user','private',1);
 INSERT INTO bots(id,name,model_provider,model_id,owner_id,created_at) VALUES('private','Private','','','a',1);
 INSERT INTO providers(id,name,api,base_url,api_key,models,created_at,shareable,owner_id) VALUES
 ('p','same','openai-completions',?1,'shared-test','model',1,1,'owner'),
 ('q','same','openai-completions',?1,'private-test','model',1,0,'a')`, upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	grant := Grant{Actor: "owner", User: "a", Kind: "provider", ID: "p"}
	if err = grant.Set(ctx, conn, true); err != nil {
		t.Fatal(err)
	}
	q := sqlc.New(conn)
	model := engine.ModelRef{Provider: "p", ModelID: "model"}
	grantVersion, err := q.HTTPAccount(ctx, sqlc.HTTPAccountParams{UserID: "a", RuntimeID: "private", ProviderID: "p"})
	if err != nil {
		t.Fatal(err)
	}
	transport := providerTransport{q: q, user: "a", runtimeID: "private", model: model,
		grant: grantVersion.GrantVersion + "/" + model.ModelID, base: upstream.Client().Transport}
	client := transport.client()
	send := func(url string) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url+"/chat/completions", strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		res, err := client.Do(req)
		if err != nil {
			return err
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("status %d", res.StatusCode)
		}
		return nil
	}
	if err = send(upstream.URL); err != nil {
		t.Fatal(err)
	}
	edit := sqlc.SaveAccountProviderParams{ID: "p", OwnerID: "owner", Name: "same", Api: "openai-completions", BaseUrl: replacement.URL, ApiKey: "replacement-test", Models: "model"}
	if _, err = q.SaveAccountProvider(ctx, edit); err == nil {
		t.Error("active grant allowed change to the second endpoint")
	}
	if err = send(replacement.URL); !errors.Is(err, ErrDenied) || redirected.Load() != 0 {
		t.Errorf("new destination before revoke: %v, calls %d", err, redirected.Load())
	}
	protocol := edit
	protocol.BaseUrl, protocol.Api = upstream.URL, "openai-responses"
	if _, err = q.SaveAccountProvider(ctx, protocol); err == nil {
		t.Error("active grant allowed protocol change")
	}
	if _, err = conn.ExecContext(ctx, "UPDATE providers SET base_url=? WHERE id='p'", replacement.URL); err == nil {
		t.Error("direct update changed the endpoint")
	}
	if err = send(upstream.URL); err != nil {
		t.Fatal(err)
	}
	if err = grant.Set(ctx, conn, false); err != nil {
		t.Fatal(err)
	}
	if err = send(upstream.URL); !errors.Is(err, ErrDenied) || calls.Load() != 2 {
		t.Fatalf("retry: %v calls %d", err, calls.Load())
	}
	if err = grant.Set(ctx, conn, true); err != nil {
		t.Fatal(err)
	}
	if err = send(upstream.URL); !errors.Is(err, ErrDenied) || calls.Load() != 2 {
		t.Fatalf("same endpoint revived the stale retry: %v, calls %d", err, calls.Load())
	}
	if err = grant.Set(ctx, conn, false); err != nil {
		t.Fatal(err)
	}
	if _, err = q.SaveAccountProvider(ctx, edit); err != nil {
		t.Fatal(err)
	}
	if err = send(replacement.URL); !errors.Is(err, ErrDenied) || redirected.Load() != 0 {
		t.Fatalf("new destination before regrant: %v, calls %d", err, redirected.Load())
	}
	if err = grant.Set(ctx, conn, true); err != nil {
		t.Fatal(err)
	}
	if err = send(upstream.URL); !errors.Is(err, ErrDenied) || calls.Load() != 2 {
		t.Fatalf("stale retry after regrant: %v, calls %d", err, calls.Load())
	}
	newGrant, err := q.HTTPAccount(ctx, sqlc.HTTPAccountParams{UserID: "a", RuntimeID: "private", ProviderID: "p"})
	if err != nil {
		t.Fatal(err)
	}
	transport.grant = newGrant.GrantVersion + "/" + model.ModelID
	transport.base = replacement.Client().Transport
	client = transport.client()
	if err = send(replacement.URL); err != nil || redirected.Load() != 1 {
		t.Fatalf("new destination after regrant: %v, calls %d", err, redirected.Load())
	}
}
