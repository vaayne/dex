package telegram

import (
	"encoding/xml"
	"errors"
	"io"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/recally-io/dex/internal/channel"
)

func TestUserTelegramReadsListsHeadingsAndQuotesInOneRichMessage(t *testing.T) {
	t.Parallel()
	// Given a document with nested lists, a multi-part item and a multi-part quote.
	body := "# h1\n\n## h2\n\n### h3\n\n#### h4\n\n##### h5\n\n###### h6\n\n**1. 章节**\n\n**Mixed** text\n\n3. First\n\n   Second\n\n   - [x] done\n   - [ ] todo\n\n> One\n>\n> Two\n\n| `a\\|b` |\n| --- |\n\nControl\x01<&\uFFFF"
	// When it renders, then each native structure survives with legal text.
	parts := renderRich(body)
	if len(parts) != 1 {
		t.Fatal("reply did not fit")
	}
	html := parts[0].Rich.HTML
	for _, want := range []string{"<h1>h1</h1>", "<h2>h2</h2>", "<h3>h3</h3>", "<h4>h4</h4>", "<h5>h5</h5>", "<h6>h6</h6>", "<h3>1. 章节</h3>", "<p><b>Mixed</b> text</p>", `<ol start="3"><li><p>First</p><p>Second</p><ul><li>☑ done</li><li>☐ todo</li></ul></li></ol>`, "<blockquote><p>One</p><p>Two</p></blockquote>", "<code>a|b</code>", "Control&lt;&amp;"} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q in %s", want, html)
		}
	}
	if err := xml.Unmarshal([]byte("<root>"+html+"</root>"), &struct{}{}); err != nil {
		t.Fatal(err)
	}
}

func TestUserTelegramCanReadOversizedTargetsAndNativeContinuations(t *testing.T) {
	t.Parallel()
	target := "https://example.test/" + strings.Repeat("z", 16<<10)
	raw := strings.Repeat("[label][id] ", 1000) + "\n\n[id]: " + target
	parts := renderRich(raw)
	var rendered strings.Builder
	for _, p := range parts {
		rendered.WriteString(p.Rich.HTML)
	}
	if strings.Count(rendered.String(), "label〔1〕") != 1000 || strings.Count(rendered.String(), target) != 1 || rendered.Len() > 2*len(raw) {
		t.Fatalf("missing or multiplied target: %d bytes", rendered.Len())
	}
	for _, raw := range []string{
		"3. " + strings.Repeat("item\n4. ", 600) + "last",
		"```go\n" + strings.Repeat("code line\n", 7000) + "code end\n```",
		"| header |\n| --- |\n" + strings.Repeat("| row value |\n", 510),
		"> " + strings.Repeat("再说。", 20000) + "末尾",
	} {
		parts = renderRich(raw)
		if len(parts) < 2 {
			t.Fatalf("expected native continuation for %.20q", raw)
		}
		for i, p := range parts {
			validateRichPart(t, p.Rich.HTML)
			for _, want := range []struct{ prefix, marker string }{{"3.", "<ol start="}, {"```", "<pre><code"}, {"| header", "<th>header</th>"}, {"> ", "<blockquote>"}} {
				if strings.HasPrefix(raw, want.prefix) && !strings.Contains(p.Rich.HTML, want.marker) {
					t.Fatalf("part %d lost %q", i, want.marker)
				}
			}
		}
	}
}

func validateRichPart(t *testing.T, payload string) {
	t.Helper()
	dec := xml.NewDecoder(strings.NewReader("<root>" + payload + "</root>"))
	chars, blocks, depth := 0, 0, -1
	for {
		token, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		switch s := token.(type) {
		case xml.CharData:
			chars += utf8.RuneCount(s)
		case xml.StartElement:
			depth++
			if depth > richDepth {
				t.Fatalf("too many levels: %d", depth)
			}
			switch s.Name.Local {
			case "p", "pre", "table", "tr", "ul", "ol", "li", "blockquote", "hr", "h1", "h2", "h3", "h4", "h5", "h6":
				blocks++
			}
		case xml.EndElement:
			depth--
		}
	}
	if chars > richCharacters || blocks > richBlocks || payload == "" {
		t.Fatalf("invalid rich part: %d chars, %d blocks", chars, blocks)
	}
}

func TestUserTelegramReadsLongAllowedURLWithoutMakingRestrictedURLClickable(t *testing.T) {
	t.Parallel()
	good := "https://example.test/" + strings.Repeat("a", 1100)
	bad := "javascript:" + strings.Repeat("a", 1100)
	raw := "[allowed](" + good + ") [restricted](" + bad + ")"
	parts := renderRich(raw)
	if len(parts) != 1 {
		t.Fatalf("unexpected parts: %d", len(parts))
	}
	payload := parts[0].Rich.HTML
	if !strings.Contains(payload, "allowed ("+good+")") || !strings.Contains(payload, "restricted") || strings.Contains(payload, bad) || strings.Contains(payload, "<a ") {
		t.Fatalf("URL fallback changed scheme policy or dropped text: %q", payload)
	}
}

func TestUserReceivesEntireMegabyteThroughTelegramParts(t *testing.T) {
	t.Parallel()
	want := "START" + strings.Repeat("x", 50*richCharacters) + "END"
	parts := new(Bot).Parts(channel.Reply{Status: "done", Answer: want})
	if len(parts) <= 50 {
		t.Fatalf("received only %d parts", len(parts))
	}
	var got strings.Builder
	for _, p := range parts {
		validateRichPart(t, p.Rich.HTML)
		got.WriteString(strings.TrimSuffix(strings.TrimPrefix(p.Rich.HTML, "<p>"), "</p>"))
	}
	if got.String() != want {
		t.Fatalf("delivered %d bytes, want %d in order", got.Len(), len(want))
	}
}
