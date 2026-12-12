package markdown

import (
	"bytes"

	"github.com/yuin/goldmark/ast"
)

// ReferenceRanges covers actual links, reference images and definitions.
// WeChat still applies its official filter to inline images, but must not
// alter the destination, title, label, or escape syntax of retained links.
func (doc *Document) ReferenceRanges() []InlineRange {
	var ranges []InlineRange
	_ = ast.Walk(doc.AST, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		if def, ok := n.(*ast.LinkReferenceDefinition); ok && def.Lines().Len() > 0 {
			ranges = append(ranges, InlineRange{def.Pos(), def.Lines().At(def.Lines().Len() - 1).Stop})
		} else if link, ok := n.(*ast.AutoLink); ok {
			if span, ok := doc.autoLinkSpan(link); ok {
				ranges = append(ranges, span)
			}
		} else if n.Kind() == ast.KindLink || reference(n) != nil {
			if span, ok := doc.span(n); ok {
				ranges = append(ranges, span)
			}
			return ast.WalkSkipChildren, nil
		}
		return ast.WalkContinue, nil
	})
	return ranges
}

// Linkify can consume one preceding delimiter when it recognizes a bare URL.
// Explicit angle-bracket autolinks include their delimiters in the span.
func (doc *Document) autoLinkSpan(n *ast.AutoLink) (InlineRange, bool) {
	start := n.Pos()
	if start < 0 || start >= len(doc.Source) {
		return InlineRange{}, false
	}
	label := n.Label(doc.Source)
	source := doc.Source[start:]
	if len(source) > len(label)+1 && source[0] == '<' && source[1+len(label)] == '>' && bytes.HasPrefix(source[1:], label) {
		return InlineRange{start, start + len(label) + 2}, true
	}
	if !bytes.HasPrefix(source, label) {
		start++
		source = source[1:]
	}
	if !bytes.HasPrefix(source, label) {
		return InlineRange{}, false
	}
	return InlineRange{start, start + len(label)}, true
}

// A cut inside fitting inline code can turn a literal URL into a live link.
func (doc *Document) codeSpan(n *ast.CodeSpan) (InlineRange, bool) {
	start := n.Pos()
	if start < 0 || start >= len(doc.Source) {
		return InlineRange{}, false
	}
	raw := doc.Source[start:]
	width := len(raw) - len(bytes.TrimLeft(raw, "`"))
	if width == 0 {
		return InlineRange{}, false
	}
	for at := width; at < len(raw); {
		i := bytes.IndexByte(raw[at:], '`')
		if i < 0 {
			break
		}
		at += i
		run := len(raw[at:]) - len(bytes.TrimLeft(raw[at:], "`"))
		at += run
		if run == width {
			return InlineRange{start, start + at}, true
		}
	}
	return InlineRange{}, false
}

func inlineLimit(n ast.Node, end int) int {
	for at := n; at.Parent() != nil; at = at.Parent() {
		if at.Parent().Type() == ast.TypeBlock {
			lines := at.Parent().Lines()
			if lines.Len() > 0 {
				end = min(end, lines.At(lines.Len()-1).Stop)
			}
		}
		if next := at.NextSibling(); next != nil && next.Pos() > n.Pos() {
			return min(end, next.Pos())
		}
		if at.Parent().Type() == ast.TypeBlock {
			break
		}
	}
	return end
}

// CodeBlockRanges returns source offsets for code lines in any container.
// A fenced code block also covers its opening line, including the info string.
func (doc *Document) CodeBlockRanges() []InlineRange {
	var ranges []InlineRange
	_ = ast.Walk(doc.AST, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n.(type) {
		case *ast.FencedCodeBlock, *ast.CodeBlock:
			start, end := n.Pos(), n.Pos()
			if n.Lines().Len() > 0 {
				start = min(start, n.Lines().At(0).Start)
				end = n.Lines().At(n.Lines().Len() - 1).Stop
			}
			if n.Kind() == ast.KindFencedCodeBlock && end == start && start >= 0 && start < len(doc.Source) {
				// An empty fenced block has no body segments, but still has an opener.
				if lf := bytes.IndexByte(doc.Source[start:], '\n'); lf >= 0 {
					end = start + lf + 1
				} else {
					end = len(doc.Source)
				}
			}
			if start >= 0 && end > start && end <= len(doc.Source) {
				ranges = append(ranges, InlineRange{start, end})
			}
			return ast.WalkSkipChildren, nil
		}
		return ast.WalkContinue, nil
	})
	return ranges
}
