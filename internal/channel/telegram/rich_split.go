package telegram

import (
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/recally-io/dex/internal/channel"
	"github.com/recally-io/dex/internal/channel/markdown"
	"github.com/yuin/goldmark/ast"
	extast "github.com/yuin/goldmark/extension/ast"
)

type richFormat struct {
	doc      *markdown.Document
	fallback map[ast.Node]string
	links    map[*markdown.RefTarget][2]string
}

type richFragment struct {
	html               string
	characters, blocks int
}

func (f richFragment) fits(characters, blocks int) bool {
	return f.characters <= characters && f.blocks <= blocks
}

func (b *richBuilder) fragment() richFragment {
	return richFragment{b.html.String(), b.characters, b.blocks}
}

func (f *richFormat) builder() *richBuilder { return &richBuilder{source: f.doc.Source, format: f} }

func (b *richBuilder) nodeLink(n ast.Node, destination []byte) (string, string) {
	if b.format == nil {
		return richLink(destination)
	}
	if b.format.fallback[n] != "" {
		return "", ""
	}
	t := b.format.doc.LinkTarget(n)
	if t == nil {
		return richLink(destination)
	}
	markup, ok := b.format.links[t]
	if !ok {
		markup[0], markup[1] = richLink(destination)
		b.format.links[t] = markup
	}
	return markup[0], markup[1]
}

func renderRich(input string) []channel.Part {
	doc := markdown.Parse(input)
	format := &richFormat{doc: doc, links: make(map[*markdown.RefTarget][2]string)}
	visible := make(map[*markdown.RefTarget]bool)
	var appendix []string
	format.fallback, appendix = doc.LinkFallbacks(func(_ ast.Node, t *markdown.RefTarget, _ string, _ bool) bool {
		if show, ok := visible[t]; ok {
			return show
		}
		show := (len(t.Destination) > 1024 || len(escapeRichText(t.Destination)) > 1024) && richLinkAllowed(t.Destination)
		visible[t] = show
		return show
	})
	var parts []channel.Part
	type entry struct {
		f        richFragment
		trailing bool
	}
	var pending []entry
	chars, blocks, tail := 0, 0, 0
	flush := func() {
		if len(pending) == 0 {
			return
		}
		var html strings.Builder
		for _, e := range pending {
			if html.Len() > 0 {
				html.WriteString("\n\n")
			}
			html.WriteString(e.f.html)
		}
		parts = append(parts, channel.Part{Rich: &channel.RichMessage{Version: 1, HTML: html.String()}})
		pending = pending[:0]
		chars, blocks, tail = 0, 0, 0
	}
	appendEntry := func(e entry) {
		if len(pending) > 0 {
			chars += 2
		}
		pending = append(pending, e)
		chars += e.f.characters
		blocks += e.f.blocks
		if e.trailing {
			tail++
		} else {
			tail = 0
		}
	}
	tailSize := func() (int, int) {
		tailChars, tailBlocks := 2*tail, 0 // Include the separator before the next block.
		for _, e := range pending[len(pending)-tail:] {
			tailChars += e.f.characters
			tailBlocks += e.f.blocks
		}
		return tailChars, tailBlocks
	}
	moveTail := func() {
		if tail == 0 || len(pending) == tail {
			return
		}
		carry := append([]entry(nil), pending[len(pending)-tail:]...)
		pending = pending[:len(pending)-tail]
		flush()
		for _, e := range carry {
			appendEntry(e)
		}
	}
	add := func(f richFragment, trailing bool) {
		if f.html == "" {
			return
		}
		if len(pending) > 0 && !f.fits(richCharacters-chars-2, richBlocks-blocks) {
			tailChars, tailBlocks := tailSize()
			if !trailing && tail > 0 && tail < len(pending) && f.fits(richCharacters-tailChars, richBlocks-tailBlocks) {
				moveTail()
			} else {
				flush()
			}
		}
		appendEntry(entry{f, trailing})
	}
	for _, block := range doc.Blocks {
		n := block.Node
		trailing := block.Kind == markdown.KindHeading || block.Kind == markdown.KindThematicBreak || block.Promoted
		var chunks []richFragment
		switch {
		case block.Promoted:
			chunks = format.splitInline(n.FirstChild(), "h3", 0, richCharacters)
		case block.OversizedTable:
			chunks = literalRich(block.Raw, richCharacters)
		default:
			chunks = format.splitBlock(n, 0, richCharacters, richBlocks)
		}
		if len(chunks) > 0 && tail > 0 && !trailing {
			tailChars, tailBlocks := tailSize()
			if !chunks[0].fits(richCharacters-tailChars, richBlocks-tailBlocks) && tailBlocks < richBlocks && tailChars < richCharacters {
				// A continued paragraph or code block can start beside its heading.
				switch n.Kind() {
				case ast.KindParagraph, ast.KindCodeBlock, ast.KindFencedCodeBlock:
					moveTail()
					lead := richCharacters - chars - 2
					if lead > 0 && blocks < richBlocks {
						open, closer := "<p>", "</p>"
						var tokens []richToken
						switch {
						case block.OversizedTable:
							tokens = []richToken{{text: block.Raw}}
						case n.Kind() == ast.KindParagraph:
							tokens = format.inline(n, 1)
						default:
							open, closer = codeOpen(n, doc.Source), "</code></pre>"
							tokens = []richToken{{text: string(n.Lines().Value(doc.Source))}}
						}
						chunks = splitRichTextLeading(tokens, open, closer, richCharacters, lead)
					}
				}
			}
		}
		for _, chunk := range chunks {
			add(chunk, trailing)
		}
	}
	if len(doc.Blocks) == 0 {
		for _, chunk := range literalRich(string(doc.Source), richCharacters) {
			add(chunk, false)
		}
	}
	for _, entry := range appendix {
		for _, chunk := range literalRich(entry, richCharacters) {
			add(chunk, false)
		}
	}
	flush()
	return parts
}

type richToken struct{ text, open, close string }

func (b *richBuilder) openInline(open, endTag string) {
	if b.tokens != nil {
		*b.tokens = append(*b.tokens, richToken{open: open, close: endTag})
		return
	}
	b.html.WriteString(open)
}
func (b *richBuilder) closeInline(endTag string) {
	if b.tokens != nil {
		*b.tokens = append(*b.tokens, richToken{close: endTag})
		return
	}
	b.html.WriteString(endTag)
}

func literalRich(text string, chars int) []richFragment {
	return splitRichText([]richToken{{text: text}}, "<p>", "</p>", chars)
}

func splitRichText(tokens []richToken, start, end string, maxChars int) []richFragment {
	return splitRichTextLeading(tokens, start, end, maxChars, maxChars)
}

func splitRichTextLeading(tokens []richToken, start, end string, maxChars, lead int) []richFragment {
	limit := lead
	var chunks []richFragment
	var current strings.Builder
	var wrappers []richToken
	chars := 0
	current.WriteString(start)
	flush := func() {
		for _, wrapper := range slices.Backward(wrappers) {
			current.WriteString(wrapper.close)
		}
		current.WriteString(end)
		chunks = append(chunks, richFragment{current.String(), chars, 1})
		current.Reset()
		current.WriteString(start)
		chars = 0
		limit = maxChars
		for _, tag := range wrappers {
			current.WriteString(tag.open)
		}
	}
	for _, token := range tokens {
		switch {
		case token.open != "":
			current.WriteString(token.open)
			wrappers = append(wrappers, token)
		case token.close != "":
			current.WriteString(token.close)
			wrappers = wrappers[:len(wrappers)-1]
		default:
			raw := token.text
			if !utf8.ValidString(raw) || strings.ContainsFunc(raw, func(r rune) bool { return !legalXML(r) }) {
				raw = strings.Map(func(r rune) rune {
					if !legalXML(r) {
						return -1
					}
					return r
				}, raw)
			}
			for len(raw) > 0 {
				if chars == limit {
					flush()
				}
				remaining := limit - chars
				end := len(raw)
				for i := range raw {
					if remaining == 0 {
						end = i
						break
					}
					remaining--
				}
				if end < len(raw) {
					end = markdown.SplitText(raw, end)
				}
				current.WriteString(escapeRichText(raw[:end]))
				chars += utf8.RuneCountInString(raw[:end])
				raw = raw[end:]
				if len(raw) > 0 {
					flush()
				}
			}
		}
	}
	if chars > 0 || len(chunks) == 0 {
		flush()
	}
	return chunks
}

func (f *richFormat) inline(node ast.Node, depth int) []richToken {
	var tokens []richToken
	b := f.builder()
	b.tokens = &tokens
	b.inlineChildren(node, depth)
	return tokens
}

func (f *richFormat) splitInline(node ast.Node, tag string, depth, chars int) []richFragment {
	return splitRichText(f.inline(node, depth+1), "<"+tag+">", "</"+tag+">", chars)
}

func (f *richFormat) splitBlock(n ast.Node, depth, chars, blocks int) []richFragment {
	switch n := n.(type) {
	case *ast.Paragraph, *ast.TextBlock:
		return f.splitInline(n, "p", depth, chars)
	case *ast.Heading:
		return f.splitInline(n, "h"+strconv.Itoa(n.Level), depth, chars)
	case *ast.FencedCodeBlock, *ast.CodeBlock:
		return splitRichText([]richToken{{text: string(n.Lines().Value(f.doc.Source))}}, codeOpen(n, f.doc.Source), "</code></pre>", chars)
	case *ast.Blockquote:
		var children []richFragment
		wrap := depth < 12 && blocks > 1
		for c := n.FirstChild(); c != nil; c = c.NextSibling() {
			if wrap {
				children = append(children, f.splitBlock(c, depth+1, chars, blocks-1)...)
			} else {
				children = append(children, f.splitBlock(c, depth, chars, blocks)...)
			}
		}
		if !wrap {
			return children
		}
		return groupRich(children, chars, blocks, "<blockquote>", "</blockquote>", richFragment{})
	case *ast.List:
		return f.splitList(n, depth, chars, blocks)
	case *extast.Table:
		return f.splitTable(n, depth, chars, blocks)
	case *ast.ThematicBreak:
		return []richFragment{{html: "<hr/>", blocks: 1}}
	case *ast.HTMLBlock:
		raw := string(n.Lines().Value(f.doc.Source))
		if n.HasClosure() {
			raw += string(n.ClosureLine.Value(f.doc.Source))
		}
		return literalRich(raw, chars)
	}
	return nil
}

func groupRich(children []richFragment, chars, blocks int, open, endTag string, header richFragment) []richFragment {
	var out []richFragment
	var body strings.Builder
	usedChars, usedBlocks := header.characters, header.blocks+1
	flush := func() {
		if body.Len() == 0 {
			return
		}
		out = append(out, richFragment{open + header.html + body.String() + endTag, usedChars, usedBlocks})
		body.Reset()
		usedChars, usedBlocks = header.characters, header.blocks+1
	}
	for _, c := range children {
		if body.Len() > 0 && !c.fits(chars-usedChars, blocks-usedBlocks) {
			flush()
		}
		body.WriteString(c.html)
		usedChars += c.characters
		usedBlocks += c.blocks
	}
	flush()
	return out
}

func (f *richFormat) splitList(list *ast.List, depth, chars, blocks int) []richFragment {
	var out []richFragment
	var body strings.Builder
	usedChars, usedBlocks := 0, 1
	number, start := list.Start, list.Start
	tag := "ul"
	if list.IsOrdered() {
		tag = "ol"
	}
	flush := func() {
		if body.Len() == 0 {
			return
		}
		open := "<" + tag + ">"
		if list.IsOrdered() && start != 1 {
			open = `<ol start="` + strconv.Itoa(start) + `">`
		}
		out = append(out, richFragment{open + body.String() + "</" + tag + ">", usedChars, usedBlocks})
		body.Reset()
		usedChars, usedBlocks = 0, 1
	}
	for item := list.FirstChild(); item != nil; item = item.NextSibling() {
		one := item.FirstChild()
		simple := one != nil && one.NextSibling() == nil && (one.Kind() == ast.KindParagraph || one.Kind() == ast.KindTextBlock)
		var contents []richFragment
		switch {
		case depth+4 > 12 || blocks < 3:
			flush()
			mark := "• "
			if list.IsOrdered() {
				mark = strconv.Itoa(number) + ". "
			}
			out = append(out, literalRich(mark, chars)...)
			for c := one; c != nil; c = c.NextSibling() {
				out = append(out, f.splitBlock(c, depth, chars, blocks)...)
			}
			number++
			continue
		case one == nil:
			contents = []richFragment{{blocks: 1}}
		case simple:
			contents = splitRichText(f.inline(one, depth+3), "", "", chars)
		default:
			var children []richFragment
			for c := one; c != nil; c = c.NextSibling() {
				children = append(children, f.splitBlock(c, depth+2, chars, blocks-2)...)
			}
			contents = groupRich(children, chars, blocks-1, "", "", richFragment{})
			for i := range contents {
				contents[i].blocks--
			} // No markup: do not charge an extra wrapper.
		}
		for i, c := range contents {
			if i > 0 || !c.fits(chars-usedChars, blocks-usedBlocks-1) {
				flush()
			}
			if body.Len() == 0 {
				start = number
			}
			body.WriteString("<li>" + c.html + "</li>")
			usedChars += c.characters
			usedBlocks += c.blocks + 1
		}
		number++
	}
	flush()
	return out
}

func (f *richFormat) splitTable(table *extast.Table, depth, chars, blocks int) []richFragment {
	if len(table.Alignments) > 20 {
		return f.labeledTable(table, depth, chars)
	}
	header := table.FirstChild()
	render := func(row ast.Node) (richFragment, bool) {
		b := f.builder()
		b.tableRow(table, row, header, depth)
		return b.fragment(), !b.exceeded
	}
	h, ok := render(header)
	if !ok || !h.fits(chars, blocks-2) {
		return f.labeledTable(table, depth, chars)
	}
	var rows []richFragment
	for row := header.NextSibling(); row != nil; row = row.NextSibling() {
		r, ok := render(row)
		if !ok || !r.fits(chars-h.characters, blocks-h.blocks-1) {
			return f.labeledTable(table, depth, chars)
		}
		rows = append(rows, r)
	}
	if len(rows) == 0 {
		return []richFragment{{"<table>" + h.html + "</table>", h.characters, h.blocks + 1}}
	}
	return groupRich(rows, chars, blocks, "<table>", "</table>", h)
}

func (f *richFormat) labeledTable(table *extast.Table, depth, chars int) []richFragment {
	header := table.FirstChild()
	var out []richFragment
	for row := header; row != nil; row = row.NextSibling() {
		label := header.FirstChild()
		col := 1
		for cell := row.FirstChild(); cell != nil; cell = cell.NextSibling() {
			var tokens []richToken
			b := f.builder()
			b.tokens = &tokens
			if row != header {
				// Extremely long labels are sent in the header only, never
				// multiplied by the number of rows.
				if text := f.doc.LinkLabel(label); text != "" && len(text) < 256 {
					b.inlineChildren(label, depth+1)
				} else {
					b.text("Column " + strconv.Itoa(col))
				}
				b.text(": ")
			}
			b.inlineChildren(cell, depth+1)
			out = append(out, splitRichText(tokens, "<p>", "</p>", chars)...)
			label = label.NextSibling()
			col++
		}
	}
	return out
}
