package telegram

import (
	"encoding/xml"
	"fmt"
	"strings"
	"testing"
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
			if parts != nil {
				t.Fatal("mixed structure over 500 blocks fit")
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
