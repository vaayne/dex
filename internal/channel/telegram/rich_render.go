package telegram

import (
	"html"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/recally-io/dex/internal/channel"
	"github.com/recally-io/dex/internal/channel/markdown"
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

// renderRich emits only text formatting. Markdown images stay linked alt text;
// files retain the native media outbox and cannot become remote media fetches.
func renderRich(input string) []channel.Part {
	doc := markdown.Parse(input)
	b := richBuilder{source: doc.Source}
	promoted := make(map[ast.Node]bool)
	for _, block := range doc.Blocks {
		if block.Promoted {
			promoted[block.Node] = true
		}
	}
	for n := doc.AST.FirstChild(); n != nil && !b.exceeded; n = n.NextSibling() {
		if _, ok := n.(*ast.LinkReferenceDefinition); ok {
			continue
		}
		if b.html.Len() > 0 {
			b.text("\n\n")
		}
		if promoted[n] {
			b.paragraph("h3", n.FirstChild(), "", 0)
		} else {
			b.block(n, "", 0)
		}
	}
	if b.html.Len() == 0 && !b.exceeded {
		b.literal(string(doc.Source), 0)
	}
	if b.exceeded {
		return nil
	}
	return []channel.Part{{Rich: &channel.RichMessage{Version: 1, HTML: b.html.String()}}}
}

func (b *richBuilder) paragraph(tag string, root ast.Node, prefix string, depth int) {
	if !b.reserve(0, 1) {
		return
	}
	b.html.WriteString("<" + tag + ">")
	b.text(prefix)
	b.inlineChildren(root, depth+1)
	b.html.WriteString("</" + tag + ">")
}

func (b *richBuilder) inlineChildren(root ast.Node, depth int) {
	for n := root.FirstChild(); n != nil && !b.exceeded; n = n.NextSibling() {
		b.richInline(n, max(0, richDepth-depth))
	}
}

func (b *richBuilder) literal(raw string, depth int) {
	if depth >= richDepth || !b.reserve(0, 1) {
		return
	}
	b.html.WriteString("<p>")
	b.text(raw)
	b.html.WriteString("</p>")
}

func (b *richBuilder) block(node ast.Node, prefix string, depth int) {
	if b.exceeded {
		return
	}
	switch n := node.(type) {
	case *ast.Paragraph, *ast.TextBlock:
		b.paragraph("p", n, prefix, depth)
	case *ast.Heading:
		b.paragraph("h"+strconv.Itoa(n.Level), n, prefix, depth)
	case *ast.List:
		b.list(n, prefix, depth)
	case *ast.Blockquote:
		// Keep room for code and tables inside recursively nested quotations.
		if depth >= 12 {
			for c := n.FirstChild(); c != nil && !b.exceeded; c = c.NextSibling() {
				b.block(c, prefix+"> ", depth)
			}
			return
		}
		if prefix != "" {
			b.literal(prefix, depth)
		}
		if !b.reserve(0, 1) {
			return
		}
		b.html.WriteString("<blockquote>")
		for c := n.FirstChild(); c != nil && !b.exceeded; c = c.NextSibling() {
			b.block(c, "", depth+1)
		}
		b.html.WriteString("</blockquote>")
	case *ast.FencedCodeBlock, *ast.CodeBlock:
		if prefix != "" {
			b.literal(prefix, depth)
		}
		if !b.reserve(0, 1) {
			return
		}
		start := "<pre><code>"
		if code, ok := n.(*ast.FencedCodeBlock); ok {
			if lang := string(code.Language(b.source)); codeLanguage.MatchString(lang) {
				start = `<pre><code class="language-` + lang + `">`
			}
		}
		b.html.WriteString(start)
		b.text(string(n.Lines().Value(b.source)))
		b.html.WriteString("</code></pre>")
	case *extast.Table:
		if prefix != "" {
			b.literal(prefix, depth)
		}
		b.richTable(n, depth)
	case *ast.ThematicBreak:
		if prefix != "" {
			b.literal(prefix, depth)
		}
		if b.reserve(0, 1) {
			b.html.WriteString("<hr/>")
		}
	case *ast.HTMLBlock:
		raw := string(n.Lines().Value(b.source))
		if n.HasClosure() {
			raw += string(n.ClosureLine.Value(b.source))
		}
		b.literal(prefix+raw, depth)
	}
}

func (b *richBuilder) list(list *ast.List, prefix string, depth int) {
	if depth+4 > 12 {
		number := list.Start
		for item := list.FirstChild(); item != nil && !b.exceeded; item = item.NextSibling() {
			mark := "• "
			if list.IsOrdered() {
				mark = strconv.Itoa(number) + ". "
				number++
			}
			first := item.FirstChild()
			if first == nil {
				b.literal(prefix+mark, depth)
			}
			for c := first; c != nil && !b.exceeded; c = c.NextSibling() {
				if c == first {
					b.block(c, prefix+mark, depth)
				} else {
					b.block(c, "", depth)
				}
			}
		}
		return
	}
	if prefix != "" {
		b.literal(prefix, depth)
	}
	if !b.reserve(0, 1) {
		return
	}
	tag, start := "ul", "<ul>"
	if list.IsOrdered() {
		tag, start = "ol", "<ol>"
		if list.Start != 1 {
			start = `<ol start="` + strconv.Itoa(list.Start) + `">`
		}
	}
	b.html.WriteString(start)
	for item := list.FirstChild(); item != nil && !b.exceeded; item = item.NextSibling() {
		one := item.FirstChild()
		simple := one != nil && one.NextSibling() == nil && (one.Kind() == ast.KindParagraph || one.Kind() == ast.KindTextBlock)
		count := 1
		if simple || one == nil {
			count++
		} // Count the implicit paragraph, including its depth.
		if !b.reserve(0, count) {
			return
		}
		b.html.WriteString("<li>")
		if simple {
			b.inlineChildren(one, depth+3)
		} else {
			for c := one; c != nil && !b.exceeded; c = c.NextSibling() {
				b.block(c, "", depth+2)
			}
		}
		b.html.WriteString("</li>")
	}
	b.html.WriteString("</" + tag + ">")
}

func (b *richBuilder) richTable(table *extast.Table, depth int) {
	header := table.FirstChild()
	if len(table.Alignments) > 20 {
		// A wider table uses labeled paragraphs. Do not build a native table first.
		for row := header; row != nil && !b.exceeded; row = row.NextSibling() {
			label := header.FirstChild()
			column := 1
			for cell := row.FirstChild(); cell != nil && !b.exceeded; cell = cell.NextSibling() {
				if !b.reserve(0, 1) {
					return
				}
				b.html.WriteString("<p>")
				if row != header {
					if label.FirstChild() == nil {
						b.text("Column " + strconv.Itoa(column))
					} else {
						b.inlineChildren(label, depth+1)
					}
					b.text(": ")
				}
				b.inlineChildren(cell, depth+1)
				b.html.WriteString("</p>")
				label = label.NextSibling()
				column++
			}
		}
		return
	}
	if !b.reserve(0, 1) {
		return
	}
	b.html.WriteString("<table>")
	for row := header; row != nil && !b.exceeded; row = row.NextSibling() {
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
	b.html.WriteString("</table>")
}

// richInline walks iteratively. Deep formatting becomes plain nested content;
// it does not drop text or build tags beyond Telegram's nesting limit.
func (b *richBuilder) richInline(root ast.Node, remaining int) {
	type visit struct {
		ast.Node
		close string
		depth int
	}
	source := b.source
	work := []visit{{Node: root}}
	for len(work) > 0 && !b.exceeded {
		item := work[len(work)-1]
		work = work[:len(work)-1]
		if item.close != "" {
			b.html.WriteString(item.close)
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
			open, end = richLink(n.Destination)
		case *ast.Image:
			open, end = richLink(n.Destination)
			if n.FirstChild() == nil {
				b.text("image: " + string(n.Destination))
				continue
			}
		case *ast.AutoLink:
			open, end = richLink(n.URL(source))
			if item.depth >= remaining {
				open, end = "", ""
			}
			if open != "" {
				b.html.WriteString(open)
			}
			b.text(string(n.Label(source)))
			if open != "" {
				b.html.WriteString(end)
			}
			continue
		case *ast.RawHTML:
			for i := 0; i < n.Segments.Len(); i++ {
				segment := n.Segments.At(i)
				b.text(string(segment.Value(source)))
			}
			continue
		}
		depth := item.depth
		if open != "" && depth < remaining {
			b.html.WriteString(open)
			work = append(work, visit{close: end})
			depth++
		}
		for child := n.LastChild(); child != nil; child = child.PreviousSibling() {
			work = append(work, visit{Node: child, depth: depth})
		}
	}
}
func richLink(destination []byte) (string, string) {
	u, err := url.Parse(string(destination))
	escaped := escapeRichText(string(destination))
	if err == nil && len(escaped) <= 1024 && (u.Scheme == "https" || u.Scheme == "http" || u.Scheme == "tg" || u.Scheme == "mailto") {
		return `<a href="` + escaped + `">`, "</a>"
	}
	return "", ""
}
