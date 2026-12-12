package delivery

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/recally-io/dex/internal/channel"
	"github.com/recally-io/dex/internal/channel/markdown"
)

const maxSingleMessageInputBytes = 256 << 10
const previewScanBytes = 64 << 10
const webContinueSuffix = "\n\nFull answer in Web."
const previewAttempts = 16

func finalMessage(bot channel.Bot, body, reason string) (channel.Part, error) {
	preTruncated := len(body) > maxSingleMessageInputBytes
	if preTruncated {
		body = bytePrefix(body, previewScanBytes)
	}
	body = markdown.NormalizeNewlines(body)
	if preTruncated {
		// The generated notice is plain text in this path, not a potential reference.
		body = summarizeSpecBlocksWithNotice(body, "Interactive UI — open in Dex")
	} else {
		body = summarizeSpecBlocks(body)
	}
	render := func(answer string) (channel.Part, bool) {
		parts := bot.Parts(channel.Reply{Status: "done", Answer: answer})
		if len(parts) == 1 {
			return parts[0], true
		}
		return channel.Part{}, false
	}
	if !preTruncated && (reason == "" || body != "") {
		if part, ok := render(body); ok {
			return part, nil
		}
	}
	if body != "" {
		doc := markdown.Parse(body)
		if !doc.InvalidBoundaries {
			if part, ok := wholeBlockPreview(doc, preTruncated, render); ok {
				return part, nil
			}
			if part, ok := fragmentPreview(doc, preTruncated, render); ok {
				return part, nil
			}
		}
	}
	fallback := channel.Reply{Status: "done", Answer: strings.TrimSpace(webContinueSuffix)}
	if reason != "" && body == "" {
		fallback = channel.Reply{Status: "unanswered", Reason: "The request did not complete. See Web for details."}
	}
	if parts := bot.Parts(fallback); len(parts) == 1 {
		return parts[0], nil
	}
	return channel.Part{}, fmt.Errorf("%w: cannot render one platform message", channel.ErrPermanent)
}

func bytePrefix(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit]
}

type renderPreview func(string) (channel.Part, bool)

// Search an ordered set of candidates. Keep the Part that was actually
// validated rather than rendering it again or assuming byte counts are enough.
func largestPreview(cuts []int, makeText func(int) (string, bool), render renderPreview) (best channel.Part, found bool) {
	lo, hi := 0, len(cuts)
	for attempt := 0; lo < hi && attempt < previewAttempts; attempt++ {
		mid := lo + (hi-lo)/2
		if text, ok := makeText(cuts[mid]); ok {
			if part, ok := render(text + webContinueSuffix); ok {
				best, found = part, true
				lo = mid + 1
				continue
			}
		}
		hi = mid
	}
	return best, found
}

func dangling(block markdown.Block) bool {
	return block.Kind == markdown.KindHeading || block.Kind == markdown.KindThematicBreak
}

func wholeBlockPreview(doc *markdown.Document, preTruncated bool, render renderPreview) (channel.Part, bool) {
	var cuts []int
	var raw []string
	var refs []markdown.RefUse
	ends := []int{0}
	for i, block := range doc.Blocks {
		if i == len(doc.Blocks)-1 || block.UnresolvedRef {
			break
		}
		if preTruncated {
			if _, unsafe := block.UnconfirmedBracket(doc.Source); unsafe {
				break
			}
		}
		raw = append(raw, block.Raw)
		refs = append(refs, block.RefUses...)
		ends = append(ends, len(refs))
		if !dangling(block) {
			cuts = append(cuts, i+1)
		}
	}
	return largestPreview(cuts, func(k int) (string, bool) {
		return markdown.AppendBlockRefs(strings.Join(raw[:k], "\n\n"), doc, refs[:ends[k]], -1)
	}, render)
}

func fragmentPreview(doc *markdown.Document, preTruncated bool, render renderPreview) (channel.Part, bool) {
	for _, block := range doc.Blocks {
		if dangling(block) {
			continue
		}
		if block.NoFragmentPreview {
			break
		}
		switch block.Kind {
		case markdown.KindCodeBlock:
			return codePreview(doc, block, render)
		case markdown.KindParagraph:
			return paragraphPreview(doc, block, preTruncated, render)
		case markdown.KindHeading, markdown.KindThematicBreak, markdown.KindList, markdown.KindBlockquote, markdown.KindTable, markdown.KindHTMLBlock:
			// Do not take a fragment of a structural block.
		}
		break
	}
	return channel.Part{}, false
}

func codePreview(doc *markdown.Document, block markdown.Block, render renderPreview) (channel.Part, bool) {
	code := strings.TrimSuffix(string(block.Node.Lines().Value(doc.Source)), "\n")
	if code == "" {
		return channel.Part{}, false
	}
	marker, minimum, info := byte('`'), 3, ""
	if !block.IndentedCode {
		opening, _, _ := strings.Cut(block.Raw, "\n")
		opening = strings.TrimLeft(opening, " ")
		if strings.HasPrefix(opening, "```") || strings.HasPrefix(opening, "~~~") {
			marker = opening[0]
			minimum = len(opening) - len(strings.TrimLeft(opening, opening[:1]))
			info = opening[minimum:]
		}
	}
	format := func(cut int) (string, bool) {
		prefix := strings.TrimSuffix(code[:cut], "\n")
		fence := markdown.CodeFence(prefix, marker, minimum)
		return fence + info + "\n" + prefix + "\n" + fence, true
	}
	var lines []int
	for i, r := range code {
		if r == '\n' && i > 0 {
			lines = append(lines, i)
		}
	}
	lines = append(lines, len(code))
	if part, ok := largestPreview(lines, format, render); ok {
		return part, true
	}
	// The first line alone is too long; use UTF-8 boundaries within that line.
	var cuts []int
	for i := range code[:lines[0]] {
		if i > 0 {
			cuts = append(cuts, i)
		}
	}
	return largestPreview(cuts, format, render)
}

func paragraphPreview(doc *markdown.Document, block markdown.Block, preTruncated bool, render renderPreview) (channel.Part, bool) {
	limit, firstRef := len(block.Raw), len(block.Raw)
	for _, ref := range block.RefUses {
		firstRef = min(firstRef, ref.Offset)
		if _, ok := doc.FirstRefIndex[ref.NormLabel]; !ok {
			limit = min(limit, ref.Offset)
		}
	}
	if preTruncated {
		if offset, unsafe := block.UnconfirmedBracket(doc.Source); unsafe {
			limit = min(limit, offset)
		}
	}
	preferred, cuts := paragraphCuts(block, limit)
	format := func(cut int) (string, bool) {
		excerpt, ok := markdown.AppendBlockRefs(strings.TrimRight(block.Raw[:cut], " \t\n"), doc, block.RefUses, cut)
		if !ok {
			return "", false
		}
		parsed := markdown.Parse(excerpt + webContinueSuffix)
		if len(parsed.Blocks) != 2 || parsed.Blocks[1].Kind != markdown.KindParagraph || parsed.Blocks[1].Raw != strings.TrimSpace(webContinueSuffix) || !markdown.SameInlineStructure(block, cut, parsed.Blocks[0]) {
			return "", false
		}
		return excerpt, true
	}
	if part, ok := largestPreview(preferred, format, render); ok {
		return part, true
	}
	if part, ok := largestPreview(cuts, format, render); ok {
		return part, true
	}
	// Large definitions can make a linked excerpt infeasible. Try without links.
	for len(cuts) > 0 && cuts[len(cuts)-1] > firstRef {
		cuts = cuts[:len(cuts)-1]
	}
	return largestPreview(cuts, format, render)
}

// paragraphCuts only cuts direct text. AST nodes for links and formatting are
// atomic. Balance literal markup separately so a cut cannot leave an escape
// or an unmatched construct in the middle of a plain-text range.
func paragraphCuts(block markdown.Block, limit int) (preferred, cuts []int) {
	raw := block.Raw
	var stack []string
	last, runes := 0, 0
	add := func(at int, boundary rune) {
		if at <= limit && len(stack) == 0 && runes >= 20 && at > 0 && raw[at-1] != '\\' {
			if len(cuts) == 0 || cuts[len(cuts)-1] != at {
				cuts = append(cuts, at)
			}
			if strings.ContainsRune("。！？.!?\n", boundary) {
				preferred = append(preferred, at)
			}
		}
	}
	for _, span := range block.PlainInlineRanges() {
		if span.Start > limit || span.Start < last {
			break
		}
		runes += utf8.RuneCountInString(raw[last:span.Start])
		add(span.Start, 0)
		for i := span.Start; i < min(span.End, limit); {
			start := i
			r, size := utf8.DecodeRuneInString(raw[i:])
			i += size
			runes++
			top := ""
			if len(stack) > 0 {
				top = stack[len(stack)-1]
			}
			switch r {
			case '\\':
				if i == span.End {
					continue
				}
				if strings.ContainsRune("!\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~", rune(raw[i])) {
					i++
					runes++
				}
			case '[':
				stack = append(stack, "]")
			case '(':
				stack = append(stack, ")")
			case '<':
				stack = append(stack, ">")
			case ']', ')', '>':
				if top == raw[start:i] {
					stack = stack[:len(stack)-1]
				}
				if r == ']' && i < len(raw) && (raw[i] == '[' || raw[i] == '(') {
					continue
				}
			case '*', '_', '~', '`':
				for i < span.End && raw[i] == raw[start] {
					i++
					runes++
				}
				marker := raw[start:i]
				if top == marker {
					stack = stack[:len(stack)-1]
				} else {
					stack = append(stack, marker)
				}
			}
			add(i, r)
		}
		last = span.End
	}
	return preferred, cuts
}
