package telegram

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"unicode/utf8"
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

func TestRichRenderChecksEverySingleMessageBudget(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		input string
		fits  bool
	}{
		{strings.Repeat("花", 32768), true}, {strings.Repeat("花", 32769), false},
		{"[only]: https://example.test/\x01", true}, {"[only]: /" + strings.Repeat("花", 32768), false},
		{strings.Repeat("- listed\n", 249) + "\nlast", true}, {strings.Repeat("- listed\n", 250), false},
		{strings.Repeat("段落\n\n", 501), false},
	} {
		parts := renderRich(tc.input)
		if (len(parts) == 1) != tc.fits {
			t.Errorf("input %d bytes produced %d parts; fits=%v", len(tc.input), len(parts), tc.fits)
		}
		if len(parts) == 1 && strings.ContainsRune(parts[0].Rich.HTML, '\x01') {
			t.Fatal("XML control character leaked")
		}
	}
	var input strings.Builder
	for i := range 20 {
		fmt.Fprintf(&input, "%s- **item**\n", strings.Repeat("  ", i))
	}
	html := renderRich(input.String())[0].Rich.HTML
	if strings.Count(html, "item") != 20 || !strings.Contains(html, "<p>• ") {
		t.Fatalf("deep list lost or not flattened: %s", html)
	}
}

func TestRichRenderReservesBlocksForNestedTablesAndCode(t *testing.T) {
	t.Parallel()
	for _, count := range []int{245, 246} {
		body := strings.Repeat("- short\n", count) + "\n- nested\n\n  | col |\n  | --- |\n  | value |\n\n  ```\n  sample\n  ```\n\n> citation\n\nlast"
		parts := renderRich(body)
		if count == 246 {
			if len(parts) != 2 {
				t.Fatal("mixed structure over 500 blocks was not split")
			}
			continue
		}
		if len(parts) != 1 {
			t.Fatal("mixed structure within 500 blocks rejected")
		}
		html := parts[0].Rich.HTML
		for _, want := range []string{"<li><p>nested</p><table>", "<pre><code>sample", "<blockquote><p>citation</p></blockquote>"} {
			if !strings.Contains(html, want) {
				t.Errorf("missing %q", want)
			}
		}
	}
	wide := renderRich("|" + strings.Repeat("column|", 25) + "\n|" + strings.Repeat("---|", 25) + "\n| value |")
	if len(wide) != 1 || strings.Contains(wide[0].Rich.HTML, "<table>") || !strings.Contains(wide[0].Rich.HTML, "<p>column: value</p>") {
		t.Fatal("wide Telegram table was not rendered as labeled paragraphs")
	}
}

func TestUserTelegramReceivesCompleteLongReply(t *testing.T) {
	t.Parallel()
	raw := strings.Repeat("界", 32768) + "终"
	parts := renderRich(raw)
	if len(parts) != 2 || parts[0].Rich.HTML != "<p>"+raw[:32768*3]+"</p>" || parts[1].Rich.HTML != "<p>终</p>" {
		t.Fatalf("want two complete rich messages, got %d", len(parts))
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

func TestUserTelegramHeadingsStayWithBodyWhenPossible(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{
		strings.Repeat("x", 32755) + "\n\n# heading\n\n---\n\nsmall body",
		strings.Repeat("x", 32753) + "\n\n# heading\n\n" + strings.Repeat("大", 40000),
		"# heading\n\n" + strings.Repeat("大", 40000),
	} {
		var found bool
		for _, p := range renderRich(raw) {
			validateRichPart(t, p.Rich.HTML)
			if strings.Contains(p.Rich.HTML, "<h1>heading</h1>") {
				found = true
				if !strings.Contains(p.Rich.HTML, "<p>大") && !strings.Contains(p.Rich.HTML, "<p>small body") {
					t.Fatal("heading left alone despite room with first body chunk")
				}
			}
		}
		if !found {
			t.Fatal("heading discarded")
		}
	}
	for _, tc := range []struct{ raw, tag string }{{strings.Repeat("# heading\n\n", 751), "<h1>"}, {strings.Repeat("---\n\n", 751), "<hr/>"}} {
		count := 0
		for _, p := range renderRich(tc.raw) {
			validateRichPart(t, p.Rich.HTML)
			count += strings.Count(p.Rich.HTML, tc.tag)
		}
		if count != 751 {
			t.Fatalf("lost structural blocks: %d", count)
		}
	}
}

func TestUserTelegramSparseWideTablesRemainVisibleRows(t *testing.T) {
	t.Parallel()
	for _, cols := range []int{30, 300} {
		raw := "|" + strings.Repeat("h|", cols) + "\n|" + strings.Repeat("-|", cols) + "\n" + strings.Repeat("|a|\n", 499) + "|末尾|"
		var out strings.Builder
		for _, p := range renderRich(raw) {
			validateRichPart(t, p.Rich.HTML)
			out.WriteString(p.Rich.HTML)
		}
		if strings.Contains(out.String(), "<table>") || strings.Count(out.String(), "|a|") != 499 || !strings.Contains(out.String(), "|末尾|") {
			t.Fatal("sparse rows lost or reparsed as table")
		}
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
