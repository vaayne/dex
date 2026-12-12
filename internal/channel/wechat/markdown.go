package wechat

import (
	"strings"
	"unicode/utf8"

	"github.com/recally-io/dex/internal/channel/markdown"
)

func layoutMarkdown(text string) (string, bool) {
	if len(text) > 64<<10 || (len(text) > 4*2000 && !strings.ContainsAny(text, "!*_#\r\n")) {
		return "", false
	}
	doc := markdown.Parse(text)
	if len(doc.Blocks) == 0 || doc.HasUnresolvedRef {
		return filterMarkdown(markdown.NormalizeNewlines(text)), true
	}
	var blocks []string
	runes := 0
	for _, b := range doc.Blocks {
		raw := b.Raw
		if b.Promoted {
			raw = "### " + b.PromotedInner
		}
		if b.Kind != markdown.KindCodeBlock {
			raw = filterMarkdown(raw)
		}
		if strings.TrimSpace(raw) == "" {
			continue
		}
		if len(blocks) > 0 {
			runes += 2
		}
		runes += utf8.RuneCountInString(raw)
		if runes > 2000 {
			return "", false
		}
		blocks = append(blocks, raw)
	}
	if len(doc.RefDefs) > 0 {
		var refs []string
		for _, def := range doc.RefDefs {
			refs = append(refs, def.Raw)
		}
		blocks = append(blocks, strings.Join(refs, "\n"))
	}
	return strings.Join(blocks, "\n\n"), true
}

// filterMarkdown applies the official openclaw-weixin 2.4.10 final-text rules.
// Dex also preserves tilde and longer backtick fences, including nested fences.
func filterMarkdown(text string) string {
	var out strings.Builder
	var fence string
	for line := range strings.SplitAfterSeq(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if fence != "" {
			if strings.HasPrefix(trimmed, fence) && strings.Trim(trimmed, fence[:1]) == "" {
				fence = ""
			}
			out.WriteString(line)
			continue
		}
		start := strings.TrimLeft(line, " ")
		if len(line)-len(start) <= 3 && (strings.HasPrefix(start, "```") || strings.HasPrefix(start, "~~~")) {
			n := len(start) - len(strings.TrimLeft(start, start[:1]))
			fence = start[:n]
			out.WriteString(line)
			continue
		}
		if rest, ok := strings.CutPrefix(line, "###### "); ok {
			line = rest
		} else if rest, ok := strings.CutPrefix(line, "##### "); ok {
			line = rest
		}
		// Horizontal rules are supported, including spaced forms.
		compact := strings.ReplaceAll(strings.TrimSpace(line), " ", "")
		if len(compact) >= 3 && (strings.Trim(compact, "*") == "" || strings.Trim(compact, "_") == "" || strings.Trim(compact, "-") == "") {
			out.WriteString(line)
			continue
		}
		out.WriteString(filterInline(line))
	}
	return out.String()
}

func filterInline(text string) string {
	var out strings.Builder
	for len(text) > 0 {
		if text[0] == '`' {
			n := len(text) - len(strings.TrimLeft(text, "`"))
			marker := text[:n]
			if end := strings.Index(text[n:], marker); end >= 0 {
				end += 2 * n
				out.WriteString(text[:end])
				text = text[end:]
				continue
			}
		}
		if strings.HasPrefix(text, "![") {
			if bracket := strings.Index(text, "]("); bracket >= 0 {
				if end := strings.IndexByte(text[bracket+2:], ')'); end >= 0 {
					text = text[bracket+3+end:]
					continue
				}
			}
		}
		marker := ""
		switch {
		case strings.HasPrefix(text, "***"):
			marker = "***"
		case strings.HasPrefix(text, "___"):
			marker = "___"
		case strings.HasPrefix(text, "**"), strings.HasPrefix(text, "__"):
			out.WriteString(text[:2])
			text = text[2:]
			continue
		case len(text) > 1 && (text[0] == '*' || text[0] == '_') && text[1] != ' ' && text[1] != '\n':
			marker = text[:1]
		}
		if marker != "" {
			if end := closingMarker(text[len(marker):], marker); end >= 0 {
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
