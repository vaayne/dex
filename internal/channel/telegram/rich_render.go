package telegram

import (
	"html"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/yuin/goldmark/ast"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/util"
)

var codeLanguage = regexp.MustCompile(`^[A-Za-z0-9_+-]{1,32}$`)

const richCharacters = 32768
const richBlocks = 500
const richDepth = 16

type richBuilder struct {
	html               strings.Builder
	source             []byte
	characters, blocks int
	exceeded           bool
	format             *richFormat
	tokens             *[]richToken
}

func legalXML(r rune) bool {
	return (r >= 0x20 || r == '\t' || r == '\r' || r == '\n') && r != '\uFFFE' && r != '\uFFFF'
}

func escapeRichText(s string) string {
	if strings.ContainsFunc(s, func(r rune) bool { return !legalXML(r) }) || !utf8.ValidString(s) {
		s = strings.Map(func(r rune) rune {
			if !legalXML(r) {
				return -1
			}
			return r
		}, s)
	}
	return html.EscapeString(s)
}

func (b *richBuilder) reserve(characters, blocks int) bool {
	b.characters += characters
	b.blocks += blocks
	b.exceeded = b.exceeded || b.characters > richCharacters || b.blocks > richBlocks
	return !b.exceeded
}

func (b *richBuilder) text(s string) {
	if b.tokens != nil {
		*b.tokens = append(*b.tokens, richToken{text: s})
		return
	}
	if b.exceeded {
		return
	}
	count := 0
	for _, r := range s {
		if legalXML(r) {
			count++
			if count > richCharacters-b.characters {
				b.exceeded = true
				return
			}
		}
	}
	b.reserve(count, 0)
	b.html.WriteString(escapeRichText(s))
}

func (b *richBuilder) inlineChildren(root ast.Node, depth int) {
	for n := root.FirstChild(); n != nil && !b.exceeded; n = n.NextSibling() {
		b.richInline(n, max(0, richDepth-depth))
	}
}

func (b *richBuilder) tableRow(table *extast.Table, row, header ast.Node, depth int) {
	if !b.reserve(0, 1) {
		return
	}
	b.html.WriteString("<tr>")
	column := 0
	for cell := row.FirstChild(); cell != nil && !b.exceeded; cell = cell.NextSibling() {
		tag := "td"
		if row == header {
			tag = "th"
		}
		align := ""
		switch table.Alignments[column] {
		case extast.AlignRight:
			align = ` align="right"`
		case extast.AlignCenter:
			align = ` align="center"`
		case extast.AlignLeft, extast.AlignNone:
		}
		b.html.WriteString("<" + tag + align + ">")
		b.inlineChildren(cell, depth+3)
		b.html.WriteString("</" + tag + ">")
		column++
	}
	b.html.WriteString("</tr>")
}

// richInline walks iteratively. Deep formatting becomes plain nested content;
// it does not drop text or build tags beyond Telegram's nesting limit.
func (b *richBuilder) richInline(root ast.Node, remaining int) {
	type visit struct {
		ast.Node
		close  string
		suffix string
		depth  int
	}
	source := b.source
	work := []visit{{Node: root}}
	for len(work) > 0 && !b.exceeded {
		item := work[len(work)-1]
		work = work[:len(work)-1]
		if item.close != "" {
			b.closeInline(item.close)
			continue
		}
		if item.suffix != "" {
			b.text(item.suffix)
			continue
		}
		n := item.Node
		open, end := "", ""
		switch n := n.(type) {
		case *ast.Text:
			raw := n.Segment.Value(source)
			if !n.IsRaw() {
				raw = util.ResolveEntityNames(util.ResolveNumericReferences(util.UnescapePunctuations(raw)))
			}
			value := string(raw)
			if n.SoftLineBreak() || n.HardLineBreak() {
				value += "\n"
			}
			b.text(value)
			continue
		case *ast.String:
			b.text(string(n.Value))
			continue
		case *ast.CodeSpan:
			open, end = "<code>", "</code>"
		case *ast.Emphasis:
			open, end = "<i>", "</i>"
			if n.Level == 2 {
				open, end = "<b>", "</b>"
			}
		case *extast.Strikethrough:
			open, end = "<s>", "</s>"
		case *extast.TaskCheckBox:
			mark := "☐ "
			if n.IsChecked {
				mark = "☑ "
			}
			b.text(mark)
			continue
		case *ast.Link:
			open, end = b.nodeLink(n, n.Destination)
		case *ast.Image:
			open, end = b.nodeLink(n, n.Destination)
			if n.FirstChild() == nil {
				b.text("image")
			}
		case *ast.AutoLink:
			open, end = richLink(n.URL(source))
			if item.depth >= remaining {
				open, end = "", ""
			}
			if open != "" {
				b.openInline(open, end)
			}
			b.text(string(n.Label(source)))
			if open != "" {
				b.closeInline(end)
			}
			continue
		case *ast.RawHTML:
			for i := 0; i < n.Segments.Len(); i++ {
				segment := n.Segments.At(i)
				b.text(string(segment.Value(source)))
			}
			continue
		}
		if b.format != nil {
			if suffix := b.format.fallback[n]; suffix != "" {
				work = append(work, visit{suffix: suffix})
			}
		}
		depth := item.depth
		if open != "" && depth < remaining {
			b.openInline(open, end)
			work = append(work, visit{close: end})
			depth++
		}
		for child := n.LastChild(); child != nil; child = child.PreviousSibling() {
			work = append(work, visit{Node: child, depth: depth})
		}
	}
}
func richLink(destination []byte) (string, string) {
	if len(destination) > 1024 || !richLinkAllowed(string(destination)) {
		return "", ""
	}
	escaped := escapeRichText(string(destination))
	if len(escaped) <= 1024 {
		return `<a href="` + escaped + `">`, "</a>"
	}
	return "", ""
}

func richLinkAllowed(dest string) bool {
	u, err := url.Parse(dest)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http" || u.Scheme == "tg" || u.Scheme == "mailto")
}

func codeOpen(n ast.Node, source []byte) string {
	if code, ok := n.(*ast.FencedCodeBlock); ok {
		if lang := string(code.Language(source)); codeLanguage.MatchString(lang) {
			return `<pre><code class="language-` + lang + `">`
		}
	}
	return "<pre><code>"
}
