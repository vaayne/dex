package delivery

import (
	"encoding/json/v2"
	"fmt"
	"slices"
	"strings"
)

const (
	specOpenNotice   = "[Interactive UI — open in Dex]"
	maxSummaryLines  = 8
	maxSummaryLength = 140
)

// summarizeSpecBlocks replaces fenced ```spec Generative UI blocks with a readable
// plain-text summary so IM channels do not send raw JSONL patches.
func summarizeSpecBlocks(body string) string {
	if !strings.Contains(body, "```") {
		return body
	}
	lines := strings.Split(body, "\n")
	var out []string
	var fence string
	var specLines []string
	changed := false

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if fence == "" {
			if ticks, ok := openSpecFence(trimmed); ok {
				fence = ticks
				specLines = specLines[:0]
				changed = true
				continue
			}
			out = append(out, line)
			continue
		}
		if isClosingFence(trimmed, fence) {
			out = append(out, formatSpecSummary(strings.Join(specLines, "\n")))
			fence = ""
			specLines = specLines[:0]
			continue
		}
		specLines = append(specLines, line)
	}
	if fence != "" {
		out = append(out, formatSpecSummary(strings.Join(specLines, "\n")))
	}
	if !changed {
		return body
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func openSpecFence(trimmed string) (string, bool) {
	if !strings.HasPrefix(trimmed, "```") {
		return "", false
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == '`' {
		n++
	}
	if strings.EqualFold(strings.TrimSpace(trimmed[n:]), "spec") {
		return trimmed[:n], true
	}
	return "", false
}

func isClosingFence(trimmed, fence string) bool {
	if !strings.HasPrefix(trimmed, fence) {
		return false
	}
	return strings.Trim(trimmed, "`") == ""
}

type specPatch struct {
	Op    string         `json:"op"`
	Path  string         `json:"path"`
	Value map[string]any `json:"value"`
}

type specElement struct {
	Type  string         `json:"type"`
	Props map[string]any `json:"props"`
}

type specDocument struct {
	Root     string                 `json:"root"`
	Elements map[string]specElement `json:"elements"`
}

func formatSpecSummary(raw string) string {
	var summary []string
	addLine := func(line string) {
		line = strings.Join(strings.Fields(line), " ")
		if line == "" || len(summary) >= maxSummaryLines {
			return
		}
		runes := []rune(line)
		if len(runes) > maxSummaryLength {
			line = string(runes[:maxSummaryLength-1]) + "…"
		}
		if !slices.Contains(summary, line) {
			summary = append(summary, line)
		}
	}

	trimmed := strings.TrimSpace(raw)
	var doc specDocument
	if strings.HasPrefix(trimmed, "{") && json.Unmarshal([]byte(trimmed), &doc) == nil && doc.Root != "" && len(doc.Elements) > 0 {
		keys := make([]string, 0, len(doc.Elements))
		for k := range doc.Elements {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		if root, ok := doc.Elements[doc.Root]; ok {
			extractElementSummary(root.Type, root.Props, addLine)
		}
		for _, k := range keys {
			if k == doc.Root {
				continue
			}
			el := doc.Elements[k]
			extractElementSummary(el.Type, el.Props, addLine)
		}
	} else {
		for line := range strings.SplitSeq(raw, "\n") {
			line = strings.TrimSpace(line)
			if !strings.HasPrefix(line, "{") {
				continue
			}
			var patch specPatch
			if err := json.Unmarshal([]byte(line), &patch); err != nil {
				continue
			}
			if !strings.HasPrefix(patch.Path, "/elements/") || patch.Value == nil {
				continue
			}
			typ, _ := patch.Value["type"].(string)
			props, _ := patch.Value["props"].(map[string]any)
			extractElementSummary(typ, props, addLine)
		}
	}

	if len(summary) == 0 {
		return specOpenNotice
	}
	return strings.Join(summary, "\n") + "\n" + specOpenNotice
}

func extractElementSummary(typ string, props map[string]any, add func(string)) {
	if props == nil {
		return
	}
	str := func(key string) string {
		v, _ := props[key].(string)
		return strings.TrimSpace(v)
	}
	switch typ {
	case "Card":
		if title := str("title"); title != "" {
			add(title)
		}
		if desc := str("description"); desc != "" {
			add(desc)
		}
	case "Heading":
		if text := str("text"); text != "" {
			add(text)
		}
	case "Metric":
		label, value, detail := str("label"), str("value"), str("detail")
		if label != "" && value != "" {
			if detail != "" {
				add(fmt.Sprintf("%s: %s (%s)", label, value, detail))
			} else {
				add(fmt.Sprintf("%s: %s", label, value))
			}
		}
	case "Alert":
		title, desc := str("title"), str("description")
		switch {
		case title != "" && desc != "":
			add(title + ": " + desc)
		case title != "":
			add(title)
		case desc != "":
			add(desc)
		}
	case "Text":
		if text := str("text"); text != "" {
			add(text)
		}
	case "Table":
		if caption := str("caption"); caption != "" {
			add(caption)
		}
		extractTableSummary(props, add)
	}
}

func extractTableSummary(props map[string]any, add func(string)) {
	rawCols, _ := props["columns"].([]any)
	rawRows, _ := props["rows"].([]any)
	if len(rawCols) == 0 || len(rawRows) == 0 {
		return
	}
	type col struct{ key, label string }
	cols := make([]col, 0, len(rawCols))
	for _, item := range rawCols {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		key, _ := m["key"].(string)
		label, _ := m["label"].(string)
		if key == "" {
			continue
		}
		cols = append(cols, col{key: key, label: strings.TrimSpace(label)})
	}
	if len(cols) == 0 {
		return
	}
	for _, item := range rawRows {
		row, ok := item.(map[string]any)
		if !ok {
			continue
		}
		parts := make([]string, 0, len(cols))
		for _, c := range cols {
			val, exists := row[c.key]
			if !exists || val == nil {
				continue
			}
			formatted := strings.TrimSpace(fmt.Sprint(val))
			if formatted == "" {
				continue
			}
			if c.label != "" {
				parts = append(parts, c.label+": "+formatted)
			} else {
				parts = append(parts, formatted)
			}
		}
		if len(parts) > 0 {
			add(strings.Join(parts, " | "))
		}
	}
}
