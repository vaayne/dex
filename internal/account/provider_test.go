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
)

func TestUserRetriesWithCurrentGrants(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := db.Open(ctx, filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer shared-test" {
			t.Error("wrong account")
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer upstream.Close()
	_, err = conn.ExecContext(ctx, `INSERT INTO users(id,name,role,default_bot_id,created_at) VALUES('a','A','user','private',1);
 INSERT INTO bots(id,name,model_provider,model_id,owner_id,created_at) VALUES('private','Private','','','a',1);
 INSERT INTO providers(id,name,api,base_url,api_key,created_at,shareable,owner_id) VALUES
 ('p','same','openai-completions',?1,'shared-test',1,1,'owner'),
 ('q','same','openai-completions',?1,'private-test',1,0,'a')`, upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	grant := Grant{Actor: "owner", User: "a", Kind: "provider", ID: "p"}
	if err = grant.Set(ctx, conn, true); err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: providerTransport{q: sqlc.New(conn), user: "a", runtimeID: "private", provider: "p", base: upstream.Client().Transport}}
	send := func() error {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, upstream.URL+"/chat/completions", strings.NewReader("{}"))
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
	if err = send(); err != nil {
		t.Fatal(err)
	}
	if err = grant.Set(ctx, conn, false); err != nil {
		t.Fatal(err)
	}
	if err = send(); !errors.Is(err, ErrDenied) || calls.Load() != 1 {
		t.Fatalf("retry: %v calls %d", err, calls.Load())
	}
}
