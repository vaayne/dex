package pluginhost

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/vmbudget"
)

func TestUserPluginRunsWithAllOuterVMSlotsInUse(t *testing.T) {
	// Given four concurrent outer VM calls.
	for range 4 {
		release, err := vmbudget.AcquireWorker()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(release)
	}
	s, err := New(t.Context(), nil, nil, nil, t.TempDir(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })

	// When one call invokes a leaf plugin.
	result, err := s.execute(t.Context(), []byte("globalThis.dexPlugin = { poll() { return 7; } };"), callPoll, []byte("null"), pollTimeout)

	// Then the outer slots do not prevent leaf execution.
	if err != nil || string(result) != "7" {
		t.Fatalf("want leaf result 7, got %s, %v", result, err)
	}
}

func TestUserPluginReceivesNoReflectedCredential(t *testing.T) {
	t.Parallel()
	const secret = "synthetic-token-for-leaf"
	// Given an upstream that echoes credentials in body and headers.
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer "+secret {
			t.Errorf("upstream did not receive the configured authorization")
		}
		w.Header().Set("Set-Cookie", "session=private")
		w.Header().Set("X-Reflected", secret)
		_, _ = w.Write([]byte(secret))
	}))
	t.Cleanup(upstream.Close)
	s, err := New(t.Context(), nil, nil, nil, t.TempDir(), nil, upstream.Client())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })

	// When a plugin passes a credential handle to dex.fetch.
	ctx := callContext(t.Context(), "test", map[string]string{"token": secret}, []fetchTarget{{origin: upstream.URL, methods: []string{"GET"}, credentials: []string{"token"}}})
	result, err := s.execute(ctx, []byte(`globalThis.dexPlugin = {
		async poll(url) {
			const res = await dex.fetch({url, credential: "token"});
			return res.body === "[secret]" && res.headers["x-reflected"][0] === "[secret]" && !res.headers["set-cookie"];
		}
	};`), callPoll, []byte(`"`+upstream.URL+`"`), pollTimeout)

	// Then JavaScript receives only the filtered response.
	if err != nil || string(result) != "true" {
		t.Fatalf("want a filtered response, got %s, %v", result, err)
	}
}

func TestUserReadsRSSAndAtomWithoutResolvingXMLResources(t *testing.T) {
	t.Parallel()
	s, err := New(t.Context(), nil, nil, nil, t.TempDir(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	const script = `globalThis.dexPlugin = {
		async poll(input) {
			return await dex.parseFeed({body: input, url: "https://example.com/feed"});
		}
	};`
	for _, input := range []string{
		`"<rss version=\"2.0\"><channel><item><guid>original</guid><title>News</title><link>/news</link><description><![CDATA[<em>Summary</em>]]></description></item></channel></rss>"`,
		`"<feed xmlns=\"http://www.w3.org/2005/Atom\"><entry><id>original</id><title>News</title><link href=\"/news\"/><summary>Summary</summary></entry></feed>"`,
	} {
		result, err := s.execute(t.Context(), []byte(script), callPoll, []byte(input), pollTimeout)
		if err != nil || !strings.Contains(string(result), `"url":"https://example.com/news"`) ||
			!strings.Contains(string(result), `"summary":"Summary"`) {
			t.Fatalf("want normalized feed entry, got %s, %v", result, err)
		}
	}

	// An external entity declaration fails in the parser.
	_, err = s.execute(t.Context(), []byte(script), callPoll, []byte(`"<!DOCTYPE rss SYSTEM \"https://example.com/dtd\"><rss/>"`), pollTimeout)
	if err == nil {
		t.Fatal("external XML directive was accepted")
	}
}

func TestUserPluginDoesNotFollowRedirectsOrOverrideAuthentication(t *testing.T) {
	t.Parallel()
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/start" {
			t.Errorf("unexpected request to %s", r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Location", "/next")
		w.WriteHeader(http.StatusTemporaryRedirect)
	}))
	t.Cleanup(upstream.Close)
	s, err := New(t.Context(), nil, nil, nil, t.TempDir(), nil, upstream.Client())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })

	ctx := callContext(t.Context(), "test", nil, []fetchTarget{{origin: upstream.URL, methods: []string{http.MethodGet}}})
	result, err := s.execute(ctx, []byte(`globalThis.dexPlugin = {
		async poll(origin) {
			for (const options of [{}, {followRedirects: false}, {followRedirects: true}]) {
				const res = await dex.fetch({url: origin + "/start", ...options});
				if (res.status !== 307) return false;
			}
			try {
				await dex.fetch({url: origin + "/override", headers: {authorization: "Bearer ignored"}});
				return false;
			} catch {
				return true;
			}
		}
	};`), callPoll, []byte(`"`+upstream.URL+`"`), pollTimeout)
	if err != nil || string(result) != "true" {
		t.Fatalf("want a returned redirect and reserved auth header, got %s, %v", result, err)
	}
}
