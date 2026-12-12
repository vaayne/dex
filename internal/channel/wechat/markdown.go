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
	var out []string
	var part []markdown.Fragment
	current := ""
	flush := func() {
		if current != "" {
			out = append(out, current)
		}
		part, current = part[:0], ""
	}
	consume := func(s markdown.Section) {
		for at := 0; at < len(s.Body); {
			try := func(base []markdown.Fragment, end int) (string, bool) {
				if end-at > 4*wechatTextRunes {
					return "", false
				}
				candidate := base
				candidate = append(candidate, markdown.Fragment{Section: s, Start: at, End: end})
				text, ok := doc.JoinedComponent(candidate, true)
				return text, ok && fits(text)
			}
			split := func(base []markdown.Fragment) (int, string, bool) {
				end := doc.SectionEnd(s, at, 4*wechatTextRunes, func(end int) bool { _, ok := try(base, end); return ok })
				if end == at {
					return at, "", false
				}
				text, ok := try(base, end)
				return end, text, ok
			}
			end := len(s.Body)
			next, ok := try(part, end)
			if !ok && !s.KeepsWithNext() {
				start := len(part)
				for start > 0 && part[start-1].Section.KeepsWithNext() {
					start--
				}
				if start > 0 && start < len(part) {
					// Probe the carried tail before committing the preceding part.
					base := part[start:]
					end = len(s.Body)
					next, ok = try(base, end)
					if !ok {
						end, next, ok = split(base)
					}
					if ok {
						if prefix, valid := doc.JoinedComponent(part[:start], true); valid && fits(prefix) {
							out = append(out, prefix)
							part = base
						} else {
							ok = false
						}
					}
				}
			}
			if !ok {
				if len(part) > 0 && !part[len(part)-1].Section.KeepsWithNext() && len(s.Body)-at <= 4*wechatTextRunes {
					if text, ok := doc.Component(s, at, len(s.Body), true); ok && fits(text) {
						flush()
						continue
					}
				}
				end, next, ok = split(part)
				if !ok {
					if len(part) > 0 {
						flush()
						continue
					}
					if !s.Literal {
						s, at = doc.LiteralRemainder(s, at, visible), 0
						continue
					}
					// An unwrapped rune always fits an empty WeChat part.
					_, width := utf8.DecodeRuneInString(s.Body[at:])
					end = at + width
					next = s.Body[at:end]
				}
			}
			part = append(part, markdown.Fragment{Section: s, Start: at, End: end})
			current, at = next, end
			if at < len(s.Body) {
				flush()
			}
		}
	}
	for _, sec := range sections {
		consume(sec)
	}
	for _, entry := range visible.Entries() {
		consume(markdown.Section{Body: entry, Kind: markdown.KindParagraph, Protected: true, Literal: true})
	}
	flush()
	return out
}

// filterMarkdown applies the official openclaw-weixin 2.4.10 final-text rules.
// Copy AST code lines before applying the text rules, including code inside
// a quote or list and code in the original-order reference fallback.
func filterMarkdown(text string, offset int, protected, code []markdown.InlineRange) string {
	var out strings.Builder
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
			startOffset += len(line) - len(rest)
			line = rest
		} else if rest, ok := strings.CutPrefix(line, "##### "); ok {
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
		out.WriteString(filterInline(line, syntax))
	}
	return out.String()
}

func filterInline(text, syntax string) string {
	var out strings.Builder
	for len(text) > 0 {
		view := syntax[len(syntax)-len(text):]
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
					text = text[bracket+3+end:]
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
	return out.String()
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
