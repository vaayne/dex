package markdown

import (
	"bytes"
	"strconv"
	"strings"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// RefTarget is interned within each parse. Goldmark shares the byte slices of
// a definition with its uses; cache by slice identity before comparing values.
type RefTarget struct{ Destination, Title string }

type EffectiveLink struct {
	Target *RefTarget
	Kind   ast.NodeKind
	start  int
}

func linkTargets(root ast.Node) ([]RefTarget, map[ast.Node]int, []ast.Node) {
	type identity struct {
		dest, title *byte
		dlen, tlen  int
	}
	first := func(b []byte) *byte {
		if len(b) == 0 {
			return nil
		}
		return &b[0]
	}
	bySlice := make(map[identity]int)
	byValue := make(map[RefTarget]int)
	var targets []RefTarget
	var order []ast.Node
	indices := make(map[ast.Node]int)
	_ = ast.Walk(root, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		var dest, title []byte
		switch n := n.(type) {
		case *ast.Link:
			dest, title = n.Destination, n.Title
		case *ast.Image:
			dest, title = n.Destination, n.Title
		default:
			return ast.WalkContinue, nil
		}
		key := identity{first(dest), first(title), len(dest), len(title)}
		i, ok := bySlice[key]
		if !ok {
			target := RefTarget{string(dest), string(title)}
			i, ok = byValue[target]
			if !ok {
				i = len(targets)
				targets = append(targets, target)
				byValue[target] = i
			}
			bySlice[key] = i
		}
		indices[n] = i
		order = append(order, n)
		return ast.WalkContinue, nil
	})
	return targets, indices, order
}

// EffectiveLinkTargets records the effective destination and title of each
// inline or reference link/image. Identical targets share one handle.
func EffectiveLinkTargets(src string) []EffectiveLink {
	root := dialect.Parser().Parse(text.NewReader([]byte(src)))
	targets, indices, order := linkTargets(root)
	out := make([]EffectiveLink, 0, len(order))
	for _, n := range order {
		out = append(out, EffectiveLink{&targets[indices[n]], n.Kind(), n.Pos()})
	}
	return out
}

func (doc *Document) VerifiedComponentRefs(content string, uses []RefUse) (string, bool) {
	if len(uses) == 0 {
		return content, true
	}
	def, ok := doc.componentDefinitions(uses)
	if !ok {
		return "", false
	}
	candidates := doc.componentCandidates(content, def)

	for _, candidate := range candidates {
		parsed := EffectiveLinkTargets(candidate.text)
		if len(parsed) != len(uses) {
			continue
		}
		// Comparing handles rather than string contents on repeated uses avoids
		// re-scanning a long destination for each occurrence.
		checked := make(map[*RefTarget]int)
		ok := true
		for i, got := range parsed {
			u := uses[i]
			previous, seen := checked[got.Target]
			if got.Kind != u.Kind || (seen && previous != u.Target) || (!seen && *got.Target != doc.Targets[u.Target]) {
				ok = false
				break
			}
			checked[got.Target] = u.Target
		}
		if ok {
			return candidate.text, true
		}
	}
	return "", false
}

func (doc *Document) componentDefinitions(uses []RefUse) (string, bool) {
	var defs []string
	seen := make(map[int]bool)
	bytes := 0
	for _, use := range uses {
		if use.NormLabel == "" {
			continue
		}
		i, ok := doc.FirstRefIndex[use.NormLabel]
		if !ok {
			return "", false
		}
		if !seen[i] {
			seen[i] = true
			defs = append(defs, doc.RefDefs[i].Raw)
			bytes += len(doc.RefDefs[i].Raw) + 1
		}
	}
	if bytes > maxLinkRefBytes {
		return "", false
	}
	return strings.Join(defs, "\n"), true
}

type componentCandidate struct {
	text   string
	offset int
}

func (doc *Document) componentCandidates(content, def string) []componentCandidate {
	if def == "" {
		return []componentCandidate{{text: content}}
	}
	candidates := []componentCandidate{{text: content + "\n\n" + def}, {text: def + "\n\n" + content, offset: len(def) + 2}}
	if doc.HasNestedRefDef {
		candidates[0], candidates[1] = candidates[1], candidates[0]
	}
	return candidates
}

// VisibleLinks keeps one appendix for a rendering pass, including links
// downgraded only when a native wrapper proves unable to make progress.
type VisibleLinks struct {
	ids     []int
	counts  []int
	entries []string
	labels  map[int]string
}

func (doc *Document) VisibleLinks() *VisibleLinks {
	v := &VisibleLinks{ids: make([]int, len(doc.Targets)), counts: make([]int, len(doc.Targets)), labels: make(map[int]string)}
	seen := make(map[string]int, len(doc.Targets))
	for i, t := range doc.Targets {
		id, ok := seen[t.Destination]
		if !ok {
			id = i
			seen[t.Destination] = id
		}
		v.ids[i] = id
	}
	for _, n := range doc.linkOrder {
		v.counts[v.ids[doc.links[n]]]++
	}
	return v
}

func (v *VisibleLinks) Entries() []string { return v.entries }

func (v *VisibleLinks) suffix(target int, destination string) string {
	i := v.ids[target]
	counts := v.counts
	if counts[i] == 1 {
		return " (" + destination + ")"
	}
	label := v.labels[i]
	if label == "" {
		label = "〔" + strconv.Itoa(len(v.entries)+1) + "〕"
		v.labels[i] = label
		v.entries = append(v.entries, label+destination)
	}
	return label
}

// LinkFallbacks returns visible suffixes and one appendix per repeated target.
func (doc *Document) LinkFallbacks(visible func(ast.Node, *RefTarget, string, bool) bool) (map[ast.Node]string, []string) {
	v := doc.VisibleLinks()
	return doc.chooseFallbacks(v, visible), v.Entries()
}

func (doc *Document) chooseFallbacks(v *VisibleLinks, visible func(ast.Node, *RefTarget, string, bool) bool) map[ast.Node]string {
	out := make(map[ast.Node]string)
	for _, n := range doc.linkOrder {
		i := doc.links[n]
		var raw string
		ref := reference(n)
		if ref != nil {
			u := util.ToLinkReference(ref.Value)
			if j, ok := doc.FirstRefIndex[u]; ok {
				raw = doc.RefDefs[j].Raw
			}
		}
		if visible(n, &doc.Targets[i], raw, ref != nil) {
			out[n] = v.suffix(i, doc.Targets[i].Destination)
		}
	}
	return out
}

func (doc *Document) span(n ast.Node) (InlineRange, bool) {
	start, end := n.Pos(), inlineLimit(n, len(doc.Source))
	if start < 0 || start >= end || end > len(doc.Source) {
		return InlineRange{}, false
	}
	last := byte(')')
	if reference(n) != nil {
		last = ']'
	}
	i := bytes.LastIndexByte(doc.Source[start:end], last)
	if i < 0 {
		return InlineRange{}, false
	}
	return InlineRange{start, start + i + 1}, true
}

func (doc *Document) LinkLabel(n ast.Node) string {
	var label strings.Builder
	_ = ast.Walk(n, func(child ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			switch c := child.(type) {
			case *ast.Text:
				label.Write(c.Segment.Value(doc.Source))
			case *ast.String:
				label.Write(c.Value)
			}
		}
		return ast.WalkContinue, nil
	})
	return label.String()
}

func (doc *Document) LinkTarget(node ast.Node) *RefTarget {
	i, ok := doc.links[node]
	if !ok {
		return nil
	}
	return &doc.Targets[i]
}
