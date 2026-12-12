package markdown

import (
	"fmt"
	"strings"
	"testing"

	"github.com/yuin/goldmark/ast"
)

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
		if len(doc.Blocks) != 1 || !doc.Blocks[0].OversizedTable || doc.Blocks[0].Kind != KindParagraph || doc.Blocks[0].Raw != strings.TrimSuffix(source, "\n") {
			t.Fatalf("%d columns: lost over-budget table identity", cols)
		}
	}
	if doc := Parse(table(25, 5)); doc.Blocks[0].Kind != KindTable {
		t.Fatal("25-column table lost")
	}
	if doc := Parse(strings.Repeat(table(20, 200)+"\n", 3)); !doc.Blocks[2].OversizedTable {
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
		if _, ok := doc.VerifiedComponentRefs(b.Raw, b.RefUses); ok {
			t.Fatal("untracked reference accepted")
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
			body, ok := doc.VerifiedComponentRefs(doc.Blocks[0].Raw+"\n\n"+b.Raw, b.RefUses)
			if !ok || !strings.HasPrefix(body, "[r]: https://first.example") {
				t.Fatalf("preview reordered first definition: %q", body)
			}
		}
	}
}

func TestUserTerminalMarkdownFallbackDeduplicatesAliasedAndNestedTargets(t *testing.T) {
	t.Parallel()
	target := "https://example.test/" + strings.Repeat("x", 1600)
	doc := Parse("> [nested]: " + target + "\n\n[看][nested] [另][alias] [末][alias]\n\n[nested]: /shadow\n[alias]: " + target)
	visible := doc.VisibleLinks()
	sections := doc.Sections(SectionOptions{Fits: func(string) bool { return true }, Fallbacks: visible})
	if len(sections) < 2 {
		t.Fatal("expected independent quote and paragraph")
	}
	s := sections[1]
	literal := doc.LiteralRemainder(s, 0, visible)
	if !literal.Literal || strings.Count(literal.Body, "〔1〕") != 3 || strings.Contains(literal.Body, target) || len(visible.Entries()) != 1 || visible.Entries()[0] != "〔1〕"+target {
		t.Fatalf("terminal rewrite multiplied or changed target: %q (%d entries)", literal.Body, len(visible.Entries()))
	}
}

func TestUserResolvedLinkEscapesBackslashesQuotesAndLineBreaksInTitle(t *testing.T) {
	t.Parallel()
	target := RefTarget{Destination: "/guide", Title: "first\\\n\"second\"\\"}
	got := inlineLink("文档", ast.KindLink, target)
	const want = `[文档](</guide> "first\\ \"second\"\\")`
	if got != want {
		t.Fatalf("inline link = %s, want %s", got, want)
	}
	effective := EffectiveLinkTargets(got)
	if len(effective) != 1 || effective[0].Target.Destination != target.Destination {
		t.Fatal("escaped title prevented the link from parsing")
	}
}
