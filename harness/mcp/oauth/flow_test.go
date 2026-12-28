package oauth_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/vaayne/dex/harness/mcp/oauth"
	"golang.org/x/oauth2"
)

func TestAuthorizationAndRefresh(t *testing.T) {
	t.Parallel()
	client := oauth.ClientInformation{ClientID: "example"}
	const redirect = "http://127.0.0.1/callback"
	const resource = "https://example.invalid/mcp"
	start, verifier, err := oauth.StartAuthorization("https://example.invalid", oauth.StartAuthorizationOptions{
		ClientInformation: client, RedirectURL: redirect, Scope: "read", Resource: resource, State: "state",
	})
	if err != nil {
		t.Fatal(err)
	}
	q := start.Query()
	if q.Get("state") != "state" || q.Get("resource") != resource || q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") != oauth2.S256ChallengeFromVerifier(verifier) {
		t.Fatal("missing authorization binding")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodPost || r.URL.Path != "/token" || r.FormValue("client_id") != "example" || r.FormValue("resource") != resource {
			t.Error("wrong token request")
		}
		switch {
		case r.FormValue("grant_type") == "authorization_code" && r.FormValue("code_verifier") == verifier && r.FormValue("code") == "local" && r.FormValue("redirect_uri") == redirect:
			fmt.Fprint(w, `{"access_token":"initial","refresh_token":"renew","token_type":"Bearer"}`)
		case r.FormValue("grant_type") == "refresh_token" && r.FormValue("refresh_token") == "renew":
			fmt.Fprint(w, `{"access_token":"new","token_type":"Bearer"}`)
		default:
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":"invalid_grant"}`)
		}
	}))
	defer server.Close()
	opts := oauth.TokenRequestOptions{ClientInformation: client, Resource: resource}
	initial, err := oauth.ExchangeAuthorizationCode(t.Context(), server.URL, oauth.ExchangeAuthorizationCodeOptions{
		TokenRequestOptions: opts, Code: "local", CodeVerifier: verifier, RedirectURL: redirect,
	})
	if err != nil || initial.AccessToken != "initial" {
		t.Fatalf("exchange: %v", err)
	}
	refreshed, err := oauth.RefreshAuthorization(t.Context(), server.URL, oauth.RefreshAuthorizationOptions{TokenRequestOptions: opts, RefreshToken: initial.RefreshToken})
	if err != nil || refreshed.AccessToken != "new" || refreshed.RefreshToken != "renew" {
		t.Fatalf("refresh: %v", err)
	}
	_, err = oauth.RefreshAuthorization(t.Context(), server.URL, oauth.RefreshAuthorizationOptions{TokenRequestOptions: opts, RefreshToken: "revoked"})
	if failure, ok := errors.AsType[*oauth.Error](err); !ok || failure.Code != "invalid_grant" {
		t.Fatalf("revoked: %v", err)
	}
}
