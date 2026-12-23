package pluginhost

import (
	"encoding/json/v2"
	"testing"
)

func TestUserReadsFullFeedContentAlongsidePlainSummary(t *testing.T) {
	t.Parallel()
	// Given a plugin that archives the original markup.
	s, err := New(t.Context(), nil, nil, nil, t.TempDir(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	const script = `globalThis.dexPlugin = {
		async poll(body) {
			const [item] = await dex.parseFeed({body, url: "https://example.com/feed"});
			return [item.summary, item.content];
		}
	};`
	ctx := callContext(t.Context(), "archive", map[string]string{"token": "private-token"}, nil)
	for _, tc := range []struct{ name, body, content string }{
		{"RSS", `<rss xmlns:content="http://purl.org/rss/1.0/modules/content/"><channel><item><description><![CDATA[<em>Brief</em>]]></description><content:encoded><![CDATA[<p>Full private-token</p>]]></content:encoded></item></channel></rss>`, "<p>Full [secret]</p>"},
		{"Atom HTML", `<feed xmlns="http://www.w3.org/2005/Atom"><entry><summary>Brief</summary><content type="html">&lt;p&gt;Full&lt;/p&gt;</content></entry></feed>`, "<p>Full</p>"},
		{"Atom XHTML", `<feed xmlns="http://www.w3.org/2005/Atom"><entry><summary>Brief</summary><content type="xhtml"><div xmlns="http://www.w3.org/1999/xhtml"><p>Full</p></div></content></entry></feed>`, `<div xmlns="http://www.w3.org/1999/xhtml"><p>Full</p></div>`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// When the plugin reads the feed in QuickJS.
			input, err := json.Marshal(tc.body)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := s.execute(ctx, []byte(script), callPoll, input, pollTimeout)
			if err != nil {
				t.Fatal(err)
			}
			// Then the article keeps its markup and hides credentials.
			var got [2]string
			if err := json.Unmarshal(raw, &got); err != nil || got != [2]string{"Brief", tc.content} {
				t.Fatalf("want summary and full article, got %s (%v)", raw, err)
			}
		})
	}
}
