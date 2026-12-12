package wechat

import (
	"strings"
	"unicode/utf8"

	"github.com/recally-io/dex/internal/channel/markdown"
)

const wechatTextRunes = 2000

func layoutMarkdown(answer string) []string {
	doc := markdown.Parse(answer)
	fits := func(text string) bool { return utf8.RuneCountInString(text) <= wechatTextRunes }
	visible := doc.VisibleLinks()
	sections := doc.Sections(markdown.SectionOptions{Filter: filterMarkdown, WeChat: true, Fits: fits, Fallbacks: visible})
	return doc.Pack(sections, visible, 4*wechatTextRunes, func(part []markdown.Fragment) (string, bool) {
		text, ok := doc.JoinedComponent(part, true)
		return text, ok && fits(text)
	})
}

// filterMarkdown applies the official openclaw-weixin 2.4.10 final-text rules.
// Copy AST code lines before applying the text rules, including code inside
// a quote or list and code in the original-order reference fallback.
func filterMarkdown(text string, offset int, protected, code []markdown.InlineRange) (string, []markdown.InlineRange) {
	var out strings.Builder
	var deleted []markdown.InlineRange
	for line := range strings.SplitAfterSeq(text, "\n") {
		startOffset := offset
		offset += len(line)
		for len(protected) > 0 && protected[0].End <= startOffset {
			protected = protected[1:]
		}
		for len(code) > 0 && code[0].End <= startOffset {
			code = code[1:]
		}
		if len(code) > 0 && code[0].Start < offset {
			out.WriteString(line)
			continue
		}
		if rest, ok := strings.CutPrefix(line, "###### "); ok {
			deleted = append(deleted, markdown.InlineRange{Start: startOffset, End: startOffset + len(line) - len(rest)})
			startOffset += len(line) - len(rest)
			line = rest
		} else if rest, ok := strings.CutPrefix(line, "##### "); ok {
			deleted = append(deleted, markdown.InlineRange{Start: startOffset, End: startOffset + len(line) - len(rest)})
			startOffset += len(line) - len(rest)
			line = rest
		}
		// Horizontal rules are supported, including spaced forms.
		compact := strings.ReplaceAll(strings.TrimSpace(line), " ", "")
		if len(compact) >= 3 && (strings.Trim(compact, "*") == "" || strings.Trim(compact, "_") == "" || strings.Trim(compact, "-") == "") {
			out.WriteString(line)
			continue
		}
		// Mask syntax inside retained references for recognition only. Copy the
		// original bytes to the message, including any CJK punctuation in a label.
		var mask []byte
		for _, span := range protected {
			if span.Start >= offset {
				break
			}
			if span.End <= startOffset {
				continue
			}
			if mask == nil {
				mask = []byte(line)
			}
			for i := max(0, span.Start-startOffset); i < min(len(line), span.End-startOffset); i++ {
				if strings.ContainsRune("!*_[]()`", rune(mask[i])) {
					mask[i] = 'x'
				}
			}
		}
		syntax := line
		if mask != nil {
			syntax = string(mask)
		}
		filterInline(&out, line, syntax, func(start, end int) {
			deleted = append(deleted, markdown.InlineRange{Start: startOffset + start, End: startOffset + end})
		})
	}
	return out.String(), deleted
}

func filterInline(out *strings.Builder, text, syntax string, remove func(int, int)) {
	for len(text) > 0 {
		offset := len(syntax) - len(text)
		view := syntax[offset:]
		if view[0] == '`' {
			n := len(text) - len(strings.TrimLeft(view, "`"))
			marker := text[:n]
			if end := strings.Index(view[n:], marker); end >= 0 {
				end += 2 * n
				out.WriteString(text[:end])
				text = text[end:]
				continue
			}
		}
		if strings.HasPrefix(view, "![") {
			if bracket := strings.Index(view, "]("); bracket >= 0 {
				if end := strings.IndexByte(view[bracket+2:], ')'); end >= 0 {
					width := bracket + 3 + end
					remove(offset, offset+width)
					text = text[width:]
					continue
				}
			}
		}
		marker := ""
		switch {
		case strings.HasPrefix(view, "***"):
			marker = "***"
		case strings.HasPrefix(view, "___"):
			marker = "___"
		case strings.HasPrefix(view, "**"), strings.HasPrefix(view, "__"):
			out.WriteString(text[:2])
			text = text[2:]
			continue
		case len(text) > 1 && (view[0] == '*' || view[0] == '_') && view[1] != ' ' && view[1] != '\n':
			marker = text[:1]
		}
		if marker != "" {
			if end := closingMarker(view[len(marker):], marker); end >= 0 {
				content := text[len(marker) : len(marker)+end]
				if containsCJK(content) {
					remove(offset, offset+len(marker))
					closeAt := offset + len(marker) + end
					remove(closeAt, closeAt+len(marker))
					out.WriteString(content)
				} else {
					out.WriteString(marker)
					out.WriteString(content)
					out.WriteString(marker)
				}
				text = text[end+2*len(marker):]
				continue
			}
		}
		out.WriteByte(text[0])
		text = text[1:]
	}
}

func closingMarker(text, marker string) int {
	for i := 0; i < len(text); i++ {
		if text[i] == '\n' && len(marker) == 1 {
			return -1
		}
		if strings.HasPrefix(text[i:], marker) {
			if len(marker) == 1 && i+1 < len(text) && text[i+1] == marker[0] {
				i++
				continue
			}
			return i
		}
	}
	return -1
}

func containsCJK(text string) bool {
	return strings.ContainsFunc(text, func(r rune) bool {
		return r >= 0x2e80 && r <= 0x9fff || r >= 0xac00 && r <= 0xd7af || r >= 0xf900 && r <= 0xfaff
	})
}
