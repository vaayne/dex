package markdown

import (
	"bytes"
	"slices"
	"strings"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// UnconfirmedBracket finds the first potential reference in ordinary inline
// text. A truncated document cannot tell whether a definition follows its end.
func (b Block) UnconfirmedBracket(source []byte) (int, bool) {
	first := len(b.Raw)
	_ = ast.Walk(b.Node, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n := n.(type) {
		case *ast.Link, *ast.Image, *ast.AutoLink, *ast.CodeSpan, *ast.CodeBlock, *ast.FencedCodeBlock, *ast.RawHTML, *ast.LinkReferenceDefinition:
			return ast.WalkSkipChildren, nil
		case *ast.Text:
			for i := max(b.Start, n.Segment.Start); i < min(n.Segment.Stop, b.Start+first); i++ {
				if source[i] == '[' && !escaped(source, b.Start, i) {
					first = i - b.Start
					return ast.WalkStop, nil
				}
			}
		}
		return ast.WalkContinue, nil
	})
	return first, first < len(b.Raw)
}

func escaped(source []byte, start, pos int) bool {
	end := pos
	for pos > start && source[pos-1] == '\\' {
		pos--
	}
	return (end-pos)%2 != 0
}

// PlainInlineRanges exposes only direct paragraph text, never descendants of
// an inline construct. Offsets are relative to the original block.
func (b Block) PlainInlineRanges() []InlineRange {
	var out []InlineRange
	for n := b.Node.FirstChild(); n != nil; n = n.NextSibling() {
		var start, end int
		switch n := n.(type) {
		case *ast.Text:
			start, end = n.Segment.Start-b.Start, n.Segment.Stop-b.Start
		case *ast.String:
			start = n.Pos() - b.Start
			if start < 0 || start > len(b.Raw) || !strings.HasPrefix(b.Raw[start:], string(n.Value)) {
				continue
			}
			end = start + len(n.Value)
		default:
			continue
		}
		if start >= 0 && start < end && end <= len(b.Raw) {
			out = append(out, InlineRange{start, end})
		}
	}
	return out
}

type inlineToken struct {
	kind               ast.NodeKind
	destination, title string
	level              int
	close              bool
}

// SameInlineStructure compares the retained inline constructs with the
// reparse. Plain text may end sooner; links and formatting must not change.
func SameInlineStructure(original Block, cut int, parsed Block) bool {
	shape := func(b Block, limit int) []inlineToken {
		var out []inlineToken
		for child := b.Node.FirstChild(); child != nil; child = child.NextSibling() {
			if child.Pos()-b.Start >= limit {
				break
			}
			_ = ast.Walk(child, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
				token := inlineToken{kind: n.Kind(), close: !entering}
				switch n := n.(type) {
				case *ast.Text, *ast.String:
					return ast.WalkContinue, nil
				case *ast.Link:
					token.destination, token.title = string(n.Destination), string(n.Title)
				case *ast.Image:
					token.destination, token.title = string(n.Destination), string(n.Title)
				case *ast.Emphasis:
					token.level = n.Level
				}
				out = append(out, token)
				return ast.WalkContinue, nil
			})
		}
		return out
	}
	return slices.Equal(shape(original, cut), shape(parsed, len(parsed.Raw)))
}

// ReferenceRanges contains the source of actual reference links, images and
// definitions. A text filter must not change their labels or destinations.
func (doc *Document) ReferenceRanges() []InlineRange {
	var ranges []InlineRange
	_ = ast.Walk(doc.AST, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		if def, ok := n.(*ast.LinkReferenceDefinition); ok && def.Lines().Len() > 0 {
			ranges = append(ranges, InlineRange{def.Pos(), def.Lines().At(def.Lines().Len() - 1).Stop})
		} else if ref := reference(n); ref != nil {
			start := n.Pos()
			end := inlineLimit(n, len(doc.Source))
			if start >= 0 && start < end && end <= len(doc.Source) {
				// Between a resolved reference and the next node only container
				// delimiters can remain. The last bracket ends the reference.
				if last := bytes.LastIndexByte(doc.Source[start:end], ']'); last >= 0 {
					ranges = append(ranges, InlineRange{start, start + last + 1})
				}
			}
			return ast.WalkSkipChildren, nil
		}
		return ast.WalkContinue, nil
	})
	return ranges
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

// PreservesReferences checks that a source transformation did not change the
// sequence or targets of its reference links and reference images.
func (doc *Document) PreservesReferences(output string) bool {
	type target struct {
		kind                      ast.NodeKind
		label, destination, title string
	}
	targets := func(root ast.Node) []target {
		var out []target
		_ = ast.Walk(root, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
			if ref := reference(n); entering && ref != nil {
				value := target{kind: n.Kind(), label: util.ToLinkReference(ref.Value)}
				switch n := n.(type) {
				case *ast.Link:
					value.destination, value.title = string(n.Destination), string(n.Title)
				case *ast.Image:
					value.destination, value.title = string(n.Destination), string(n.Title)
				}
				out = append(out, value)
			}
			return ast.WalkContinue, nil
		})
		return out
	}
	original := targets(doc.AST)
	if len(original) == 0 {
		return true
	}
	return slices.Equal(original, targets(dialect.Parser().Parse(text.NewReader([]byte(output)))))
}
