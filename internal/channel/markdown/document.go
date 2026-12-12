// Package markdown parses the shared Markdown view of a channel reply.
// Callers must treat documents and their nodes as read-only.
package markdown

import (
	"bytes"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

type BlockKind uint8

const (
	KindParagraph BlockKind = iota + 1
	KindHeading
	KindList
	KindBlockquote
	KindCodeBlock
	KindTable
	KindThematicBreak
	KindHTMLBlock
)

const maxLinkRefDefs = 256
const maxLinkRefBytes = 16 << 10

type LinkRefDef struct{ NormLabel, Raw string }

// InlineRange is a half-open byte range within Block.Raw.
type InlineRange struct{ Start, End int }

type RefUse struct {
	NormLabel string
	Offset    int
}
type Block struct {
	Kind                                                                    BlockKind
	HeadingLevel                                                            int
	Promoted, SetextHeading, IndentedCode, NoFragmentPreview, UnresolvedRef bool
	Raw, PromotedInner                                                      string
	RefUses                                                                 []RefUse
	Node                                                                    ast.Node
	Start                                                                   int // Source offset of Raw.
}

type Document struct {
	Source                              []byte
	AST                                 *ast.Document
	Blocks                              []Block
	RefDefs                             []LinkRefDef
	FirstRefIndex                       map[string]int
	RefBudgetExceeded, HasUnresolvedRef bool
	HasNestedRefDef                     bool
	// InvalidBoundaries prevents source-based previews when node positions disagree.
	InvalidBoundaries bool
}

var newlines = strings.NewReplacer("\r\n", "\n", "\r", "\n")
var dialect = goldmark.New(goldmark.WithExtensions(extension.Linkify, extension.Strikethrough, extension.TaskList, boundedTableExtension{}))

func NormalizeNewlines(s string) string {
	if !strings.ContainsRune(s, '\r') {
		return s
	}
	return newlines.Replace(s)
}

func Parse(input string) *Document {
	input = NormalizeNewlines(input)
	source := []byte(input)
	root, _ := dialect.Parser().Parse(text.NewReader(source)).(*ast.Document)
	doc := &Document{Source: source, AST: root}
	nestedFirst := doc.nestedFirstRefs()
	type boundary struct {
		node  ast.Node
		start int
	}
	var bounds []boundary
	for n := doc.AST.FirstChild(); n != nil; n = n.NextSibling() {
		pos := n.Pos()
		if _, ok := n.(*extast.Table); ok && n.FirstChild() != nil && n.FirstChild().Pos() >= 0 {
			pos = n.FirstChild().Pos()
		}
		if pos < 0 || pos > len(source) {
			doc.InvalidBoundaries = true
			return doc
		}
		start := bytes.LastIndexByte(source[:pos], '\n') + 1
		if len(bounds) > 0 && start <= bounds[len(bounds)-1].start {
			doc.InvalidBoundaries = true
			return doc
		}
		bounds = append(bounds, boundary{n, start})
	}
	bounds = append(bounds, boundary{start: len(input)})
	refBytes := 0
	for i, edge := range bounds[:len(bounds)-1] {
		raw := trimTrailingBlankLines(input[edge.start:bounds[i+1].start])
		switch n := edge.node.(type) {
		case *ast.LinkReferenceDefinition:
			if doc.RefBudgetExceeded || len(doc.RefDefs) >= maxLinkRefDefs || refBytes+len(raw) > maxLinkRefBytes {
				doc.RefBudgetExceeded = true
				continue
			}
			label := util.ToLinkReference(n.Label)
			if doc.FirstRefIndex == nil {
				doc.FirstRefIndex = make(map[string]int)
			}
			if _, exists := doc.FirstRefIndex[label]; !exists && !nestedFirst[label] {
				doc.FirstRefIndex[label] = len(doc.RefDefs)
			}
			doc.RefDefs = append(doc.RefDefs, LinkRefDef{label, raw})
			refBytes += len(raw)
		default:
			block := Block{Raw: raw, Node: n, Start: edge.start}
			switch n := n.(type) {
			case *ast.Paragraph:
				block.Kind = KindParagraph
				_, block.NoFragmentPreview = n.AttributeString(attrOversizedTable)
			case *ast.Heading:
				block.Kind, block.HeadingLevel = KindHeading, n.Level
				// A Setext heading has an underline after the last inline source line.
				if n.Lines().Len() > 0 {
					last := n.Lines().At(n.Lines().Len() - 1)
					rest := input[min(bounds[i+1].start, last.Stop):bounds[i+1].start]
					underline := strings.TrimSpace(rest)
					block.SetextHeading = underline != "" && strings.Trim(underline, "=-") == ""
				}
			case *ast.List:
				block.Kind = KindList
			case *ast.Blockquote:
				block.Kind = KindBlockquote
			case *ast.FencedCodeBlock:
				block.Kind = KindCodeBlock
			case *ast.CodeBlock:
				block.Kind, block.IndentedCode = KindCodeBlock, true
			case *extast.Table:
				block.Kind = KindTable
			case *ast.ThematicBreak:
				block.Kind = KindThematicBreak
			case *ast.HTMLBlock:
				block.Kind = KindHTMLBlock
			}
			doc.Blocks = append(doc.Blocks, block)
		}
	}
	for i := range doc.Blocks {
		block := &doc.Blocks[i]
		if i < len(doc.Blocks)-1 {
			promote(block, source)
		}
		doc.collectUses(block)
	}
	return doc
}

func trimTrailingBlankLines(s string) string {
	s = strings.TrimSuffix(s, "\n")
	for {
		i := strings.LastIndexByte(s, '\n')
		if i < 0 || strings.TrimSpace(s[i+1:]) != "" {
			return s
		}
		s = s[:i]
	}
}

// nestedFirstRefs follows source order, including definitions inside containers.
// A later top-level definition cannot stand in for an earlier nested one.
func (doc *Document) nestedFirstRefs() map[string]bool {
	var first map[string]bool
	_ = ast.Walk(doc.AST, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if def, ok := n.(*ast.LinkReferenceDefinition); entering && ok {
			if first == nil {
				first = make(map[string]bool)
			}
			nested := def.Parent() != doc.AST
			doc.HasNestedRefDef = doc.HasNestedRefDef || nested
			label := util.ToLinkReference(def.Label)
			if _, exists := first[label]; !exists {
				first[label] = nested
			}
		}
		return ast.WalkContinue, nil
	})
	return first
}

func reference(n ast.Node) *ast.ReferenceLink {
	switch n := n.(type) {
	case *ast.Link:
		return n.Reference
	case *ast.Image:
		return n.Reference
	default:
		return nil
	}
}

func (doc *Document) collectUses(block *Block) {
	_ = ast.Walk(block.Node, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if ref := reference(n); entering && ref != nil {
			label := util.ToLinkReference(ref.Value)
			block.RefUses = append(block.RefUses, RefUse{label, max(0, n.Pos()-block.Start)})
			if _, ok := doc.FirstRefIndex[label]; !ok {
				block.UnresolvedRef, doc.HasUnresolvedRef = true, true
			}
		}
		return ast.WalkContinue, nil
	})
}

// AppendBlockRefs adds only the first definition of each retained reference.
// A missing definition makes the fragment unsafe to render.
func AppendBlockRefs(md string, doc *Document, uses []RefUse, maxOffset int) (string, bool) {
	if len(uses) == 0 {
		return md, true
	}
	seen := make(map[int]bool)
	for _, use := range uses {
		if maxOffset >= 0 && use.Offset >= maxOffset {
			continue
		}
		i, ok := doc.FirstRefIndex[use.NormLabel]
		if !ok {
			return "", false
		}
		seen[i] = true
	}
	if len(seen) == 0 {
		return md, true
	}
	var refs []string
	size := len("\n\n")
	for i, def := range doc.RefDefs {
		if !seen[i] {
			continue
		}
		size += len(def.Raw)
		if len(refs) > 0 {
			size++ // Include the separator between definitions.
		}
		if size > maxLinkRefBytes {
			return "", false
		}
		refs = append(refs, def.Raw)
	}
	if doc.HasNestedRefDef {
		// Keep globally first top-level definitions ahead of retained nested duplicates.
		return strings.Join(refs, "\n") + "\n\n" + md, true
	}
	return md + "\n\n" + strings.Join(refs, "\n"), true
}

var numberedHeading = regexp.MustCompile(`^(?:[0-9]+\.[\p{Z}\t]+\S|[0-9]+[、．][\p{Z}\t]*\S|[（(][0-9]+[)）][\p{Z}\t]*\S|[一二三四五六七八九十百]+[、．][\p{Z}\t]*\S|第[一二三四五六七八九十0-9]+[章节部分步条篇项])`)

func promote(b *Block, source []byte) {
	p, ok := b.Node.(*ast.Paragraph)
	if !ok || b.NoFragmentPreview || p.Lines().Len() != 1 || p.ChildCount() != 1 {
		return
	}
	strong, ok := p.FirstChild().(*ast.Emphasis)
	if !ok || strong.Level != 2 {
		return
	}
	var plain strings.Builder
	for n := strong.FirstChild(); n != nil; n = n.NextSibling() {
		switch n := n.(type) {
		case *ast.Text:
			plain.Write(n.Segment.Value(source))
		case *ast.String:
			plain.Write(n.Value)
		case *ast.CodeSpan:
			for c := n.FirstChild(); c != nil; c = c.NextSibling() {
				if t, ok := c.(*ast.Text); ok {
					plain.Write(t.Segment.Value(source))
				}
			}
		default:
			return
		}
	}
	value := strings.TrimSpace(plain.String())
	raw := strings.TrimSpace(b.Raw)
	if n := utf8.RuneCountInString(value); n < 2 || n > 60 || !numberedHeading.MatchString(value) {
		return
	}
	if len(raw) < 4 || (raw[:2] != "**" && raw[:2] != "__") || raw[:2] != raw[len(raw)-2:] {
		return
	}
	b.Kind, b.HeadingLevel, b.Promoted, b.PromotedInner = KindHeading, 3, true, raw[2:len(raw)-2]
}

// CodeFence generates a fence that cannot close inside the code text.
func CodeFence(code string, marker byte, minimum int) string {
	run, size := 0, max(3, minimum)
	for i := range len(code) {
		if code[i] == marker {
			run++
			size = max(size, run+1)
		} else {
			run = 0
		}
	}
	return strings.Repeat(string(marker), size)
}

// CloseCodeFence adds a closing marker only when a top-level fenced code block
// is still open. Callers use it before appending Markdown outside the code.
func (b Block) CloseCodeFence() string {
	if _, ok := b.Node.(*ast.FencedCodeBlock); !ok {
		return b.Raw
	}
	opening, body, _ := strings.Cut(b.Raw, "\n")
	start := strings.TrimLeft(opening, " ")
	if start == "" {
		return b.Raw
	}
	marker := start[:1]
	minimum := len(start) - len(strings.TrimLeft(start, marker))
	last, _, hasBodyLine := strings.CutLast(body, "\n")
	if hasBodyLine {
		body = body[len(last)+1:]
	}
	end := strings.TrimLeft(body, " ")
	if len(body)-len(end) < 4 && len(end)-len(strings.TrimLeft(end, marker)) >= minimum && strings.TrimSpace(strings.TrimLeft(end, marker)) == "" {
		return b.Raw
	}
	return b.Raw + "\n" + CodeFence(body, marker[0], minimum)
}
