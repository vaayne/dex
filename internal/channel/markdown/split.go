package markdown

import (
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/util"
)

// SplitText selects a nonempty prefix at or below the byte limit if possible.
// The caller supplies the limit from its final platform budget, not the source
// length. Prefer complete lines, then sentences, then whitespace.
func SplitText(s string, limit int) int {
	limit = RuneBoundary(s, limit)
	if limit == len(s) || limit == 0 {
		return limit
	}
	line, sentence, space := 0, 0, 0
	for i, r := range s[:limit] {
		end := i + utf8.RuneLen(r)
		if end > limit {
			break
		}
		switch {
		case r == '\n':
			line = end
		case strings.ContainsRune("。！？.!?", r):
			sentence = end
		case unicode.IsSpace(r):
			space = end
		}
	}
	for _, end := range []int{line, sentence, space} {
		if end > 0 && strings.TrimSpace(s[:end]) != "" {
			return end
		}
	}
	return limit
}

func RuneBoundary(s string, at int) int {
	at = min(at, len(s))
	for at > 0 && at < len(s) && !utf8.RuneStart(s[at]) {
		at--
	}
	return at
}

// Section is a document block prepared for an independent Markdown renderer.
// Its body is consumed monotonically. Context wrappers are not source units.
type Section struct {
	Body                   string
	Kind                   BlockKind
	Protected, Literal     bool
	OversizedTable         bool
	fenceInfo, tableHeader string
	code                   bool
	links                  []sectionLink
	atomic                 []InlineRange
	quotedFences           []quotedFence
	hidden                 []InlineRange
	list                   []listStart
}

// KeepsWithNext identifies structure that should stay with following content
// when a complete heading or rule can move to the next message.
func (s Section) KeepsWithNext() bool {
	return s.Kind == KindHeading || s.Kind == KindThematicBreak
}

type listStart struct {
	start, end int
	marker     string
}

type quotedFence struct {
	bodyStart, end int
	opener, prefix string
}

type sectionLink struct {
	InlineRange
	use   RefUse
	label string
}

type SectionOptions struct {
	// Filter is called on original bytes before any generated markup.
	Filter    func(raw string, start int, refs, code []InlineRange) (string, []InlineRange)
	WeChat    bool
	Fits      func(string) bool
	Fallbacks *VisibleLinks
}

func (doc *Document) Sections(opt SectionOptions) []Section {
	if doc.InvalidBoundaries || len(doc.Blocks) == 0 {
		return []Section{{Body: string(doc.Source), Kind: KindParagraph, Protected: doc.InvalidBoundaries}}
	}
	references, code := doc.ReferenceRanges(), doc.CodeBlockRanges()
	type budgetKey struct {
		target *RefTarget
		def    string
		ref    bool
	}
	budget := make(map[budgetKey]bool)
	fallback := doc.chooseFallbacks(opt.Fallbacks, func(n ast.Node, t *RefTarget, def string, ref bool) bool {
		if opt.WeChat && n.Kind() == ast.KindImage && !ref {
			return false
		} // Official inline-image filter.
		// Short-circuit by the interned target for repeated definitions. The
		// definition's label affects its size, not the link target.
		key := budgetKey{t, "", ref}
		if ref && def != "" {
			key.def = util.ToLinkReference(reference(n).Value)
		}
		if plain := n.FirstChild(); plain != nil && plain.Pos()-n.Pos() < 12 {
			if span, ok := doc.span(n); ok && span.End-span.Start > 256 {
				body := string(doc.Source[span.Start:span.End])
				if def != "" {
					body += "\n\n" + def
				}
				if !opt.Fits(body) {
					return true
				}
			}
		}
		if show, ok := budget[key]; ok {
			return show
		}
		var show bool
		switch {
		case ref && def == "" && doc.RefBudgetExceeded && !doc.nestedFirst[util.ToLinkReference(reference(n).Value)]:
			show = true
		case ref && def != "":
			show = !opt.Fits(def + "\n\n[x]")
		case ref && len(t.Destination)+len(t.Title) >= maxLinkRefBytes:
			show = true
		case ref && def == "" && opt.WeChat && n.Kind() == ast.KindImage && opt.Fallbacks.counts[opt.Fallbacks.ids[doc.links[n]]] > 1:
			show = true
		default:
			show = !opt.Fits("[x](" + t.Destination + ")")
		}
		budget[key] = show
		return show
	})
	var out []Section
	for _, block := range doc.Blocks {
		raw := block.Raw
		if block.Kind == KindCodeBlock {
			if block.IndentedCode && opt.WeChat && opt.Fits(raw) {
				out = append(out, Section{Body: raw, Kind: block.Kind, Protected: true})
				continue
			}
			if !block.IndentedCode || opt.WeChat {
				closed := block.CloseCodeFence()
				if opt.Fits(closed) {
					out = append(out, Section{Body: closed, Kind: block.Kind, Protected: true})
					continue
				}
			}
			body := strings.TrimSuffix(string(block.Node.Lines().Value(doc.Source)), "\n")
			info := ""
			if n, ok := block.Node.(*ast.FencedCodeBlock); ok && n.Info != nil {
				info = string(n.Info.Segment.Value(doc.Source))
			}
			if opt.Fits("~~~" + info + "\nx\n~~~") {
				out = append(out, Section{Body: body, Kind: block.Kind, fenceInfo: info, code: true})
			} else {
				out = append(out, Section{Body: raw, Kind: KindParagraph, Protected: true, Literal: true})
			}
			continue
		}
		for len(references) > 0 && references[0].End <= block.Start {
			references = references[1:]
		}
		for len(code) > 0 && code[0].End <= block.Start {
			code = code[1:]
		}
		var removed []InlineRange
		if opt.Filter != nil && !block.OversizedTable {
			raw, removed = opt.Filter(raw, block.Start, references, code)
		}
		shift := 0
		if block.Promoted {
			if v := strings.TrimSpace(raw); len(v) >= 4 && (strings.HasPrefix(v, "**") || strings.HasPrefix(v, "__")) {
				shift = 2 - (len(raw) - len(strings.TrimLeftFunc(raw, unicode.IsSpace)))
				raw = "### " + v[2:len(v)-2]
			}
		} else if block.SetextHeading && !opt.WeChat {
			inner, _, _ := strings.CutLast(raw, "\n")
			inner = strings.ReplaceAll(strings.TrimSpace(inner), "\n", " ")
			before := strings.TrimRight(inner, "#")
			if len(before) < len(inner) && (before == "" || strings.HasSuffix(before, " ") || strings.HasSuffix(before, "\t")) {
				inner = before + `\` + inner[len(before):]
			}
			raw = strings.Repeat("#", block.HeadingLevel) + " " + inner
		}
		section := Section{Body: raw, Kind: block.Kind, OversizedTable: block.OversizedTable, Protected: block.OversizedTable || block.Kind == KindHTMLBlock}
		if !block.OversizedTable {
			doc.prepareLinks(block, &section, fallback, opt, removed, shift)
		}
		if doc.HasNestedRefDef && !opt.WeChat {
			section.hidden = doc.hiddenDefinitions(block, section.Body)
		}
		if strings.TrimSpace(section.Body) == "" {
			continue
		}
		if block.Kind == KindTable {
			if _, rows, ok := strings.Cut(section.Body, "\n"); ok {
				if _, rows, ok := strings.Cut(rows, "\n"); ok && rows != "" {
					header := section.Body[:len(section.Body)-len(rows)]
					first, _, _ := strings.Cut(rows, "\n")
					if len(section.links) == 0 && opt.Fits(header+first) {
						section.Body, section.tableHeader = rows, header
					} else if !opt.Fits(section.Body) && len(section.links) == 0 {
						section.Protected = true
					}
				}
			}
		}
		if n, ok := block.Node.(*ast.List); ok {
			section.list = listStarts(section.Body, n)
		}
		out = append(out, section)
	}

	return out
}

func (doc *Document) prepareLinks(block Block, sec *Section, fallbacks map[ast.Node]string, opt SectionOptions, removed []InlineRange, shift int) {
	cuts := make([]int, len(removed)+1)
	for i, edit := range removed {
		cuts[i+1] = cuts[i] + edit.End - edit.Start
	}
	locate := func(span InlineRange, at int) (int, bool) {
		original := doc.Source[span.Start:span.End]
		if !opt.WeChat && sec.Body != block.Raw {
			pos := strings.Index(sec.Body[at:], string(original))
			return at + pos, pos >= 0
		}
		i := sort.Search(len(removed), func(i int) bool { return removed[i].End > span.Start })
		if i < len(removed) && removed[i].Start < span.End {
			return 0, false
		}
		start := span.Start - block.Start - cuts[i] + shift
		return start, start >= at && span.End-span.Start <= len(sec.Body)-start && strings.HasPrefix(sec.Body[start:], string(original))
	}
	var rewritten strings.Builder
	at := 0
	keepQuote := opt.WeChat && block.Kind == KindBlockquote
	_ = ast.Walk(block.Node, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		// Do not cut a fitting URL or the inline code which makes a URL literal.
		if opt.WeChat {
			var span InlineRange
			var ok bool
			switch node := n.(type) {
			case *ast.AutoLink:
				span, ok = doc.autoLinkSpan(node)
			case *ast.CodeSpan:
				span, ok = doc.codeSpan(node)
			}
			if ok {
				if start, found := locate(span, at); found {
					width := span.End - span.Start
					end := start + width
					rewritten.WriteString(sec.Body[at:end])
					at = end
					if opt.Fits(sec.Body[start:end]) {
						sec.atomic = append(sec.atomic, InlineRange{rewritten.Len() - width, rewritten.Len()})
					}
				}
				return ast.WalkSkipChildren, nil
			}
		}
		if fence, ok := n.(*ast.FencedCodeBlock); ok && keepQuote {
			at = doc.preserveQuotedFence(block, fence, sec, &rewritten, at, opt.Fits, locate)
			return ast.WalkSkipChildren, nil
		}
		i, ok := doc.links[n]
		if !ok {
			return ast.WalkContinue, nil
		}
		ref := reference(n)
		if ref == nil && opt.WeChat && n.Kind() == ast.KindImage {
			return ast.WalkSkipChildren, nil
		}
		span, ok := doc.span(n)
		if !ok {
			return ast.WalkContinue, nil
		}
		start, ok := locate(span, at)
		if !ok {
			return ast.WalkContinue, nil
		}
		end := start + span.End - span.Start
		rewritten.WriteString(sec.Body[at:start])
		at = end
		label := doc.LinkLabel(n)
		if label == "" {
			label = "image"
		}
		if suffix, visible := fallbacks[n]; visible {
			rewritten.WriteString(label + suffix)
			return ast.WalkSkipChildren, nil
		}
		u := RefUse{Target: i, Kind: n.Kind()}
		raw := sec.Body[start:end]
		if ref != nil {
			u.NormLabel = util.ToLinkReference(ref.Value)
			if _, ok := doc.FirstRefIndex[u.NormLabel]; !ok {
				if opt.WeChat && n.Kind() == ast.KindImage {
					rewritten.WriteString(label + " (" + doc.Targets[i].Destination + ")")
					return ast.WalkSkipChildren, nil
				}
				u.NormLabel = ""
				raw = inlineLink(label, n.Kind(), doc.Targets[i])
			}
		}
		start = rewritten.Len()
		rewritten.WriteString(raw)
		sec.links = append(sec.links, sectionLink{InlineRange{start, rewritten.Len()}, u, label})
		return ast.WalkContinue, nil
	})
	if at != 0 {
		rewritten.WriteString(sec.Body[at:])
		sec.Body = rewritten.String()
	}
}

// Record the unchanged source range of a fence inside a quote. The closing
// line is optional, but when present it must not be split into visible text.
func (doc *Document) preserveQuotedFence(block Block, n *ast.FencedCodeBlock, sec *Section, out *strings.Builder, at int, fits func(string) bool, locate func(InlineRange, int) (int, bool)) int {
	for p := n.Parent(); p != nil; p = p.Parent() {
		if p.Kind() != ast.KindBlockquote {
			return at
		}
		if p == block.Node {
			break
		}
	}
	if n.Pos() < block.Start || n.Lines().Len() == 0 {
		return at
	}
	stop := block.Start + len(block.Raw)
	start := strings.LastIndexByte(string(doc.Source[block.Start:n.Pos()]), '\n') + 1 + block.Start
	opening, _, ok := strings.Cut(string(doc.Source[start:stop]), "\n")
	if !ok {
		return at
	}
	prefix := string(doc.Source[start:n.Pos()])
	bodyStart := start + len(opening) + 1
	bodyEnd := min(stop, n.Lines().At(n.Lines().Len()-1).Stop)
	fence := opening[len(prefix):]
	if fence == "" || bodyEnd <= bodyStart || !fits(opening+"\n"+prefix+"x") {
		return at
	}
	marker := fence[:1]
	width := len(fence) - len(strings.TrimLeft(fence, marker))
	if width < 3 || (marker != "`" && marker != "~") {
		return at
	}
	end := bodyEnd
	closing, _, _ := strings.Cut(string(doc.Source[bodyEnd:stop]), "\n")
	// Closing quote prefixes may use different whitespace from the opener.
	if tail, ok := quoteLineContent(closing, strings.Count(prefix, ">")); ok {
		trimmed := strings.TrimLeft(tail, " ")
		rest := strings.TrimLeft(trimmed, marker)
		if len(tail)-len(trimmed) <= 3 && len(trimmed)-len(rest) >= width && strings.Trim(rest, " \t") == "" {
			end += len(closing)
		}
	}
	literal := string(doc.Source[start:end])
	pos, ok := locate(InlineRange{start, end}, at)
	if !ok {
		return at
	}
	out.WriteString(sec.Body[at:pos])
	base := out.Len() - start
	out.WriteString(literal)
	sec.quotedFences = append(sec.quotedFences, quotedFence{base + bodyStart, base + end, opening, prefix})
	sec.atomic = append(sec.atomic, InlineRange{base + start, base + bodyStart})
	if end > bodyEnd {
		sec.atomic = append(sec.atomic, InlineRange{base + bodyEnd, base + end})
	}
	return pos + len(literal)
}

func quoteLineContent(line string, depth int) (string, bool) {
	for range depth {
		trimmed := strings.TrimLeft(line, " ")
		if len(line)-len(trimmed) > 3 || !strings.HasPrefix(trimmed, ">") {
			return "", false
		}
		line = trimmed[1:]
		if len(line) > 0 && (line[0] == ' ' || line[0] == '\t') {
			line = line[1:]
		}
	}
	return line, true
}

func inlineLink(label string, kind ast.NodeKind, target RefTarget) string {
	prefix := "["
	if kind == ast.KindImage {
		prefix = "!["
	}
	label = strings.NewReplacer(`\`, `\\`, `[`, `\[`, `]`, `\]`).Replace(label)
	title := ""
	if target.Title != "" {
		title = ` "` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", " ").Replace(target.Title) + `"`
	}
	return prefix + label + "](<" + target.Destination + ">" + title + ")"
}

// wrap also gives the byte delta for links in the original body slice.
func (s Section) wrap(raw string, start int) (string, int) {
	if s.code {
		marker := byte('`')
		if strings.ContainsRune(s.fenceInfo, '`') || len(CodeFence(raw, '`', 3)) > 64 && len(CodeFence(raw, '~', 3)) < len(CodeFence(raw, '`', 3)) {
			marker = '~'
		}
		fence := CodeFence(raw, marker, 3)
		return fence + s.fenceInfo + "\n" + strings.TrimSuffix(raw, "\n") + "\n" + fence, 0
	}
	if s.tableHeader != "" {
		return s.tableHeader + strings.TrimSuffix(raw, "\n"), len(s.tableHeader)
	}
	if start > 0 && len(s.list) > 0 {
		i := sort.Search(len(s.list), func(i int) bool { return s.list[i].start > start }) - 1
		if i >= 0 {
			item := s.list[i]
			if item.start == start && item.end-start <= len(raw) {
				return item.marker + raw[item.end-start:], len(item.marker) - (item.end - start)
			}
			// The new first line is no longer nested inside the previous fragment.
			return item.marker + " " + raw, len(item.marker) + 1
		}
	}
	if i := sort.Search(len(s.quotedFences), func(i int) bool { return s.quotedFences[i].end > start }); i < len(s.quotedFences) {
		fence := s.quotedFences[i]
		if start >= fence.bodyStart {
			shift := len(fence.opener) + 1
			if s.Body[start-1] != '\n' {
				raw = fence.prefix + raw
				shift += len(fence.prefix)
			}
			return fence.opener + "\n" + raw, shift
		}
	}
	if s.Kind == KindBlockquote && start > 0 && !strings.HasPrefix(strings.TrimLeft(raw, " \t"), ">") {
		return "> " + raw, 2
	}
	return raw, 0
}

func (s Section) linkRange(start, end int) []sectionLink {
	i := sort.Search(len(s.links), func(i int) bool { return s.links[i].End > start })
	j := i
	for j < len(s.links) && s.links[j].Start < end {
		j++
	}
	return s.links[i:j]
}

// Component renders a slice with its own link definitions. Shared renderers
// can also join several slices before attachment and verification.
func (doc *Document) Component(s Section, start, end int, wechat bool) (string, bool) {
	return doc.JoinedComponent([]Fragment{{Section: s, Start: start, End: end}}, wechat)
}

// SectionEnd selects a prefix against final rendered payload. The probe is
// bounded by the platform's body capacity even for a multi-megabyte section.
func (doc *Document) SectionEnd(s Section, start, maxBytes int, fits func(int) bool) int {
	limit := RuneBoundary(s.Body, start+maxBytes)
	atomic := func(i int) int {
		if j := sort.Search(len(s.atomic), func(j int) bool { return s.atomic[j].End > i }); j < len(s.atomic) && s.atomic[j].Start < i {
			return s.atomic[j].Start
		}
		links := s.linkRange(max(start, i-1), i+1)
		for _, l := range links {
			if l.Start < i && i < l.End {
				return l.Start
			}
		}
		return i
	}
	if limit > start && atomic(limit) == limit && fits(limit) {
		return limit
	}
	lo, hi := start, limit
	for lo < hi {
		mid := RuneBoundary(s.Body, lo+(hi-lo+1)/2)
		if mid <= lo {
			_, width := utf8.DecodeRuneInString(s.Body[lo:])
			mid = lo + width
			if mid > hi {
				break
			}
		}
		test := max(start, atomic(mid))
		if test == start || fits(test) {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	end := max(start, atomic(RuneBoundary(s.Body, lo)))
	if end == start {
		return start
	}
	semantic := start + SplitText(s.Body[start:], end-start)
	if atomic(semantic) != semantic {
		semantic = end
	}
	if s.tableHeader != "" && end != len(s.Body) && semantic > start && s.Body[semantic-1] != '\n' {
		return start
	}
	if semantic > start && semantic != end && fits(semantic) {
		return semantic
	}
	return end
}

// Fragment names the source units consumed by one platform part.
type Fragment struct {
	Section    Section
	Start, End int
}

// JoinedComponent attaches a single set of definitions to a message that
// combines several Markdown blocks (rather than independently parsed cards).
func (doc *Document) JoinedComponent(frags []Fragment, wechat bool) (string, bool) {
	// Verification must not present a short slice of a bounded table to
	// Goldmark as a fresh GFM table. When references require a reparse,
	// represent the table's original rows as fenced visible text first.
	verify := false
	for _, f := range frags {
		if len(f.Section.linkRange(f.Start, f.End)) > 0 {
			verify = true
			break
		}
	}
	var joined strings.Builder
	var uses []RefUse
	var links []sectionLink
	for _, f := range frags {
		if joined.Len() > 0 {
			joined.WriteString("\n\n")
		}
		raw, shift := f.Section.wrap(f.Section.Body[f.Start:f.End], f.Start)
		at := joined.Len() - f.Start + shift
		if verify && f.Section.OversizedTable {
			fence := CodeFence(raw, '~', 3)
			if other := CodeFence(raw, '`', 3); len(other) < len(fence) {
				fence = other
			}
			raw = fence + "\n" + strings.TrimSuffix(raw, "\n") + "\n" + fence
		}
		joined.WriteString(raw)
		for _, l := range f.Section.linkRange(f.Start, f.End) {
			if l.Start < f.Start || l.End > f.End {
				return "", false
			}
			uses = append(uses, l.use)
			l.Start += at
			l.End += at
			links = append(links, l)
		}
	}
	if text, ok := doc.VerifiedComponentRefs(joined.String(), uses); ok {
		return text, true
	}
	return doc.repairComponent(joined.String(), links, uses, wechat)
}

// repairComponent only rewrites links which become unresolved or have a
// different target in this component. Definitions are never verified in
// isolation and subsequently concatenated into a potentially different parse.
func (doc *Document) repairComponent(content string, links []sectionLink, uses []RefUse, wechat bool) (string, bool) {
	defs, _ := doc.componentDefinitions(uses)
	var affected []bool
	fewest := len(links) + 1
	for _, candidate := range doc.componentCandidates(content, defs) {
		parsed := EffectiveLinkTargets(candidate.text)
		byOffset := make(map[int]EffectiveLink, len(parsed))
		for _, got := range parsed {
			byOffset[got.start-candidate.offset] = got
		}
		bad := make([]bool, len(links))
		count := 0
		checked := make(map[*RefTarget]int)
		for i, l := range links {
			got := byOffset[l.Start]
			idx, seen := checked[got.Target]
			if got.Target == nil || got.Kind != l.use.Kind || (seen && idx != l.use.Target) || (!seen && *got.Target != doc.Targets[l.use.Target]) {
				bad[i] = true
				count++
			} else {
				checked[got.Target] = l.use.Target
			}
		}
		if count < fewest {
			fewest, affected = count, bad
		}
	}
	if fewest == 0 {
		return "", false
	} // Unexpected extra links are not an equivalence match.
	var local strings.Builder
	at := 0
	expansion := 0
	for i, l := range links {
		if !affected[i] {
			continue
		}
		if wechat && l.use.Kind == ast.KindImage {
			return "", false
		}
		local.WriteString(content[at:l.Start])
		at = l.End

		target := doc.Targets[l.use.Target]
		expansion += len(target.Destination) + len(target.Title)
		if expansion > maxLinkRefBytes {
			return "", false
		}
		local.WriteString(inlineLink(l.label, l.use.Kind, target))
		uses[i].NormLabel = ""
	}
	local.WriteString(content[at:])
	return doc.VerifiedComponentRefs(local.String(), uses)
}

// LiteralRemainder is the terminal fallback if a structure cannot fit even
// with an empty part. Convert affected links to visible text instead of
// cutting their syntax and leaving their targets behind.
func (doc *Document) LiteralRemainder(s Section, start int, visible *VisibleLinks) Section {
	if len(s.links) == 0 {
		body := s.Body[start:]
		if start == 0 {
			body = s.tableHeader + body
		}
		return Section{Body: body, Kind: KindParagraph, Protected: true, Literal: true}
	}
	var b strings.Builder
	if start == 0 {
		b.WriteString(s.tableHeader)
	}
	at := start
	for _, l := range s.linkRange(start, len(s.Body)) {
		if l.Start < at {
			continue
		}
		b.WriteString(s.Body[at:l.Start])
		at = l.End
		b.WriteString(l.label + visible.suffix(l.use.Target, doc.Targets[l.use.Target].Destination))
	}
	b.WriteString(s.Body[at:])
	return Section{Body: b.String(), Kind: KindParagraph, Protected: true, Literal: true}
}

// listStarts records only the list's own markers, not markers indented into
// child lists. Continuations reopen with the effective ordered index rather
// than an arbitrary source marker (Markdown permits repeated "1.").
func listStarts(raw string, list *ast.List) []listStart {
	if list == nil {
		return nil
	}
	var out []listStart
	offset, indent, number := 0, -1, list.Start
	for line := range strings.SplitAfterSeq(raw, "\n") {
		text := strings.TrimLeft(line, " ")
		spaces := len(line) - len(text)
		if spaces <= 3 && (indent < 0 || spaces == indent) {
			width := 0
			if list.IsOrdered() {
				for width < len(text) && text[width] >= '0' && text[width] <= '9' {
					width++
				}
			} else if len(text) > 0 && text[0] == list.Marker {
				width = 1
			}
			if width > 0 && list.IsOrdered() && width < len(text) && text[width] == list.Marker {
				width++
			}
			if width > 0 && width < len(text) && (text[width] == ' ' || text[width] == '\t') {
				indent = spaces
				marker := string(list.Marker)
				if list.IsOrdered() {
					mark := strconv.Itoa(number)
					marker = mark + marker
					number++
				}
				out = append(out, listStart{offset, offset + spaces + width, strings.Repeat(" ", spaces) + marker})
			}
		}
		offset += len(line)
	}
	return out
}

// Hidden definitions are syntax, not visible card body text. In particular,
// a nested first definition must not duplicate its target in the fallback.
func (doc *Document) hiddenDefinitions(block Block, raw string) []InlineRange {
	var out []InlineRange
	at := 0
	_ = ast.Walk(block.Node, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		def, ok := n.(*ast.LinkReferenceDefinition)
		if !entering || !ok || def.Pos() < block.Start || def.Lines().Len() == 0 {
			return ast.WalkContinue, nil
		}
		start := strings.LastIndexByte(string(doc.Source[block.Start:def.Pos()]), '\n') + 1 + block.Start
		end := min(def.Lines().At(def.Lines().Len()-1).Stop, block.Start+len(block.Raw))
		if start >= end {
			return ast.WalkContinue, nil
		}
		literal := string(doc.Source[start:end])
		if pos := strings.Index(raw[at:], literal); pos >= 0 {
			start = at + pos
			end = start + len(literal)
			out = append(out, InlineRange{start, end})
			at = end
		}
		return ast.WalkSkipChildren, nil
	})
	return out
}

// PlainFallback emits only the fragments in one card. Native links become
// visible labels with a per-card target index; a text-only platform request
// cannot rely on the card's Markdown renderer to resolve reference syntax.
func (doc *Document) PlainFallback(frags []Fragment) string {
	var body strings.Builder
	indices := make(map[int]int)
	destinations := make(map[string]int)
	var targets []string
	marker := func(i int) string { return "〔链接" + strconv.Itoa(i+1) + "〕" }
	for _, f := range frags {
		if body.Len() > 0 {
			body.WriteString("\n\n")
		}
		s := f.Section
		body.WriteString(s.tableHeader)
		at := f.Start
		hidden := s.hidden[sort.Search(len(s.hidden), func(i int) bool { return s.hidden[i].End > f.Start }):]
		writeVisible := func(a, b int) {
			for len(hidden) > 0 && hidden[0].Start < b {
				h := hidden[0]
				if h.Start > a {
					body.WriteString(s.Body[a:h.Start])
				}
				a = max(a, h.End)
				hidden = hidden[1:]
			}
			if a < b {
				body.WriteString(s.Body[a:b])
			}
		}
		for _, l := range s.linkRange(f.Start, f.End) {
			if l.Start < at || l.End > f.End {
				continue // A literal fragment has no native links to rewrite.
			}
			writeVisible(at, l.Start)
			at = l.End
			body.WriteString(l.label)
			id, ok := indices[l.use.Target]
			if !ok {
				dest := doc.Targets[l.use.Target].Destination
				if dest == "" {
					continue
				}
				id, ok = destinations[dest]
				if !ok {
					id = len(targets)
					destinations[dest] = id
					targets = append(targets, dest)
				}
				indices[l.use.Target] = id
			}
			body.WriteString(marker(id))
		}
		writeVisible(at, f.End)
	}
	for i, dest := range targets {
		if i == 0 {
			body.WriteString("\n")
		}
		body.WriteString("\n")
		body.WriteString(marker(i))
		body.WriteString(dest)
	}
	return body.String()
}
