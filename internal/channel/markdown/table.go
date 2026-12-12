package markdown

import (
	"bytes"
	"regexp"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

const (
	maxTableColumns          = 64
	maxTableCellsPerTable    = 4096
	maxTableCellsPerDocument = 8192
	attrOversizedTable       = "dex-oversized-table"
)

var tableCellsKey = parser.NewContextKey()
var delimiterCell = regexp.MustCompile(`^\s*:?-+:?\s*$`)

type boundedTableExtension struct{}

func (boundedTableExtension) Extend(m goldmark.Markdown) {
	m.Parser().AddOptions(
		parser.WithParagraphTransformers(util.Prioritized(boundedTableParagraphTransformer{extension.NewTableParagraphTransformer()}, 200)),
		parser.WithASTTransformers(util.Prioritized(extension.NewTableASTTransformer(), 0)),
	)
}

type boundedTableParagraphTransformer struct{ inner parser.ParagraphTransformer }

func (b boundedTableParagraphTransformer) Transform(node *ast.Paragraph, reader text.Reader, pc parser.Context) {
	lines, source := node.Lines(), reader.Source()
	for i := 1; i < lines.Len(); i++ {
		segment := lines.At(i)
		cols := delimiterColumns(segment.Value(source))
		if cols == 0 {
			continue
		}
		// Goldmark stops at the first valid delimiter if its header does not match.
		// Count the header too: even an invalid header would otherwise create cells.
		segment = lines.At(i - 1)
		if headerColumns(segment.Value(source)) > cols {
			return
		}
		used, _ := pc.Get(tableCellsKey).(int)
		rows := lines.Len() - i
		if cols > maxTableColumns || rows > min(maxTableCellsPerTable, maxTableCellsPerDocument-used)/cols {
			node.SetAttributeString(attrOversizedTable, true)
			return
		}
		pc.Set(tableCellsKey, used+cols*rows)
		b.inner.Transform(node, reader, pc)
		return
	}
}

func delimiterColumns(line []byte) int {
	if width, _ := util.IndentWidth(line, 0); width > 3 {
		return 0
	}
	allDash := true
	for _, c := range line {
		allDash = allDash && c == '-'
		if !util.IsSpace(c) && c != '-' && c != '|' && c != ':' {
			return 0
		}
	}
	if allDash {
		return 0
	}
	line = bytes.TrimSpace(line)
	line = bytes.TrimPrefix(line, []byte("|"))
	line = bytes.TrimSuffix(line, []byte("|"))
	count := 0
	for cell := range bytes.SplitSeq(line, []byte("|")) {
		if !delimiterCell.Match(cell) {
			return 0
		}
		count++
	}
	return count
}

func headerColumns(line []byte) int {
	line = bytes.TrimSpace(line)
	line = bytes.TrimPrefix(line, []byte("|"))
	line = bytes.TrimSuffix(line, []byte("|"))
	count, start := 0, 0
	for i, c := range line {
		if c == '|' && (i == 0 || line[i-1] != '\\') {
			count++
			start = i + 1
		}
	}
	if start < len(line) {
		count++
	}
	return count
}
