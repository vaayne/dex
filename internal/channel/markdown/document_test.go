package markdown

import (
	"fmt"
	"strings"
	"testing"

	"github.com/yuin/goldmark/ast"
	extast "github.com/yuin/goldmark/extension/ast"
)

func TestParsePreservesBlockBoundariesAndReferences(t *testing.T) {
	t.Parallel()
	input := "[Straße]: https://example.test/first\n  \"a multi\n  line title\"\n\n正文\n| `a\\|b` | 状态 |\n| --- | --- |\n| A | 可用 |\n\n[Straße]: https://example.test/second\n\n[STRASSE] [Straße][] [恢复][Straße] ![图][Straße] `[Straße]` \\[Straße] [inline](https://example.test)\n\n标题\n====\n\n    缩进\n\n~~~sh\na\n~~~\n\n<div>HTML</div>\n\n---\n\n[end]: /end"
	doc := Parse(strings.ReplaceAll(input, "\n", "\r\n"))
	want := []BlockKind{KindParagraph, KindTable, KindParagraph, KindHeading, KindCodeBlock, KindCodeBlock, KindHTMLBlock, KindThematicBreak}
	if doc.InvalidBoundaries || len(doc.Blocks) != len(want) {
		t.Fatalf("unexpected blocks: %#v", doc.Blocks)
	}
	for i, kind := range want {
		if doc.Blocks[i].Kind != kind {
			t.Fatalf("block %d: %+v", i, doc.Blocks[i])
		}
	}
	if doc.Blocks[0].Raw != "正文" || !strings.HasPrefix(doc.Blocks[1].Raw, "| `a\\|b` |") || !doc.Blocks[3].SetextHeading || !doc.Blocks[4].IndentedCode || doc.Blocks[4].Raw != "    缩进" {
		t.Fatalf("source boundaries changed: %#v", doc.Blocks)
	}
	if len(doc.RefDefs) != 3 || !strings.Contains(doc.RefDefs[0].Raw, "\"a multi\n  line title\"") || doc.RefDefs[2].Raw != "[end]: /end" {
		t.Fatalf("defs=%+v", doc.RefDefs)
	}
	b := doc.Blocks[2]
	var offsets []int
	for _, u := range b.RefUses {
		offsets = append(offsets, u.Offset)
	}
	if len(offsets) != 4 || offsets[0] != 0 || b.Raw[offsets[3]] != '!' {
		t.Fatalf("reference offsets %v in %q", offsets, b.Raw)
	}
	joined, ok := AppendBlockRefs(b.Raw, doc, b.RefUses, -1)
	if !ok || strings.Count(joined, "https://example.test/first") != 1 || strings.Contains(joined, "https://example.test/second") {
		t.Fatalf("joined %q, ok=%v", joined, ok)
	}
	table := doc.Blocks[1].Node.(*extast.Table)
	span := table.FirstChild().FirstChild().FirstChild().(*ast.CodeSpan)
	var code strings.Builder
	for c := span.FirstChild(); c != nil; c = c.NextSibling() {
		code.Write(c.(*ast.Text).Segment.Value(doc.Source))
	}
	if code.String() != "a|b" {
		t.Fatalf("pipe was not unescaped: %q", code.String())
	}
	if only := Parse("[id]: /a\n  \"title\""); len(only.Blocks) != 0 || len(only.RefDefs) != 1 {
		t.Fatalf("definitions counted as visible: %+v", only)
	}
}

func TestUserOnlySeesIndependentNumberedSectionsPromoted(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		raw      string
		promoted bool
	}{
		{"  **1. 章节**  \n\n正文", true}, {"__（2）范围__\n\n内容", true}, {"**第三章**\n\n内容", true}, {"**九、目录**\n\n内容", true},
		{"**1. 开头** 混合\n\n内容", false}, {"**1.2%**\n\n内容", false}, {"**2026.12.11**\n\n内容", false}, {"**注意：事情**\n\n内容", false},
		{"**1. " + strings.Repeat("长", 61) + "**\n\n内容", false}, {"- **1. 目录**\n\n内容", false}, {"> **1. 目录**\n\n内容", false},
		{"**1. 目录**\n\n[id]: /doc", false}, {"正文\n\n**1. 表尾**", false},
	} {
		if doc := Parse(tc.raw); doc.Blocks[0].Promoted != tc.promoted || (tc.raw == "正文\n\n**1. 表尾**" && doc.Blocks[1].Promoted) {
			t.Errorf("promotion for %q: %+v", tc.raw, doc.Blocks)
		}
	}
}

func TestSparseTablesDoNotAmplifyAST(t *testing.T) {
	t.Parallel()
	table := func(cols, rows int) string {
		return "|" + strings.Repeat("h|", cols) + "\n|" + strings.Repeat("-|", cols) + "\n" + strings.Repeat("|a|\n", rows-1)
	}
	for _, cols := range []int{30, 100, 300} {
		source := table(cols, 501)
		doc := Parse(source)
		if len(doc.Blocks) != 1 || !doc.Blocks[0].NoFragmentPreview || doc.Blocks[0].Kind != KindParagraph || doc.Blocks[0].Raw != strings.TrimSuffix(source, "\n") {
			t.Fatalf("%d columns: lost over-budget table identity", cols)
		}
	}
	if doc := Parse(table(25, 5)); doc.Blocks[0].Kind != KindTable {
		t.Fatal("25-column table lost")
	}
	if doc := Parse(strings.Repeat(table(20, 200)+"\n", 3)); !doc.Blocks[2].NoFragmentPreview {
		t.Fatal("document-wide cell budget not applied")
	}
}

func TestUntrackedReferencesFailClosed(t *testing.T) {
	t.Parallel()
	for _, defs := range []string{strings.Repeat("[dup]: /ok\n", 255), "[dup]: /" + strings.Repeat("x", 16<<10) + "\n"} {
		doc := Parse("[known] then [missing]\n\n[known]: /known\n" + defs + "[missing]: /missing")
		if !doc.RefBudgetExceeded || !doc.HasUnresolvedRef || len(doc.Blocks[0].RefUses) != 2 {
			t.Fatalf("unexpected reference budget flags: %+v", doc)
		}
		b := doc.Blocks[0]
		if _, ok := AppendBlockRefs(b.Raw, doc, b.RefUses, -1); ok {
			t.Fatal("untracked reference accepted")
		}
		cut := b.RefUses[1].Offset
		if got, ok := AppendBlockRefs(b.Raw[:cut], doc, b.RefUses, cut); !ok || !strings.Contains(got, "[known]: /known") {
			t.Fatalf("tracked link lost: %q", got)
		}
	}
	log := strings.Repeat(fmt.Sprintln("Long text log with no markup."), 17000)
	if doc := Parse(log); len(doc.Blocks) != 1 || len(doc.Blocks[0].Raw) != len(log)-1 {
		t.Fatal("large log altered")
	}
}

func TestNestedReferenceDefinitionKeepsFirstTarget(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		input       string
		nestedFirst bool
	}{
		{"> [r]: https://first.example\n\n[查看][r]\n\n[r]: https://second.example", true},
		{"[r]: https://first.example\n\n> [r]: https://second.example\n\n[查看][r]", false},
		{"- [r]: https://first.example\n\n[查看][r]\n\n[r]: https://second.example", true},
	} {
		doc := Parse(tc.input)
		b := doc.Blocks[len(doc.Blocks)-1]
		link, ok := b.Node.FirstChild().(*ast.Link)
		if !ok || string(link.Destination) != "https://first.example" || !doc.HasNestedRefDef || b.UnresolvedRef != tc.nestedFirst {
			t.Fatalf("incorrect first definition for %q: %+v", tc.input, b)
		}
		if _, ok := doc.FirstRefIndex["r"]; ok == tc.nestedFirst {
			t.Fatalf("wrong indexed definition for %q: %+v", tc.input, doc.FirstRefIndex)
		}
		if !tc.nestedFirst {
			body, ok := AppendBlockRefs(doc.Blocks[0].Raw+"\n\n"+b.Raw, doc, b.RefUses, -1)
			if !ok || !strings.HasPrefix(body, "[r]: https://first.example") {
				t.Fatalf("preview reordered first definition: %q", body)
			}
		}
	}
}

func TestUnconfirmedBracketSkipsKnownInlineAndCode(t *testing.T) {
	t.Parallel()
	input := "`[code]` \\[escaped] [inline](https://example.test) [known] ![known][] then [unseen][ref]\n\n```\n[code]\n```\n\n[known]: /guide"
	doc := Parse(input)
	b := doc.Blocks[0]
	if offset, unsafe := b.UnconfirmedBracket(doc.Source); !unsafe || !strings.HasPrefix(b.Raw[offset:], "[unseen]") {
		t.Fatalf("first unconfirmed bracket: %d %v", offset, unsafe)
	}
	if _, unsafe := doc.Blocks[1].UnconfirmedBracket(doc.Source); unsafe {
		t.Fatal("fenced code rejected as a possible reference")
	}
}
