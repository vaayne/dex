// Package toolsearch exposes matching deferred tools on the next model call.
package toolsearch

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/vaayne/dex/internal/ai"
	"github.com/vaayne/dex/internal/durable"
	"golang.org/x/text/unicode/norm"
)

const ToolSearchToolName = "tool_search"
const DefaultToolSearchLimit = 8

type ToolDetails struct {
	Loaded []string `json:"loaded"`
}

func CreateExtension() *durable.Extension {
	return &durable.Extension{Name: "tool-search", Tools: []*durable.ToolRegistration{CreateTool()}}
}

func CreateTool() *durable.ToolRegistration {
	return &durable.ToolRegistration{
		Name:        ToolSearchToolName,
		Description: "# Tool discovery\n\nSearches over deferred tool metadata with BM25 and exposes matching tools for the next model call.\n\nSome of the tools, such as tools of MCP servers, may not have been provided to you upfront, and you should use this tool (`tool_search`) to search for the required tools. For MCP tool discovery, always use `tool_search`.",
		Parameters: map[string]any{"type": "object", "required": []string{"query"}, "properties": map[string]any{
			"query": map[string]any{"type": "string", "description": "Search query for deferred tools."},
			"limit": map[string]any{"type": "number", "description": "Maximum number of tools to return. Defaults to 8."},
		}},
		Replay:  durable.ReplaySafe,
		Callers: []durable.ToolCaller{durable.CallerModel},
		Execute: search,
	}
}

func search(ctx context.Context, args any, api durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
	input, err := durable.FromJSONValue[struct {
		Query string   `json:"query"`
		Limit *float64 `json:"limit"`
	}](args)
	if err != nil {
		return durable.ToolExecutionResult{}, err
	}
	if strings.TrimSpace(input.Query) == "" {
		return durable.ToolExecutionResult{}, errors.New("query must not be empty")
	}
	limit := float64(DefaultToolSearchLimit)
	if input.Limit != nil {
		limit = *input.Limit
	}
	if limit <= 0 || math.Trunc(limit) != limit || math.IsInf(limit, 0) || math.IsNaN(limit) {
		return durable.ToolExecutionResult{}, errors.New("limit must be a positive integer")
	}
	agent, err := api.Agent(ctx)
	if err != nil {
		return durable.ToolExecutionResult{}, err
	}
	matches := rank(agent.Deferred, input.Query, int(min(limit, float64(len(agent.Deferred)))))
	loaded := make([]string, 0, len(matches))
	var control *durable.ToolControl
	text := "No matching tools found."
	if len(matches) > 0 {
		noun := "tools"
		if len(matches) == 1 {
			noun = "tool"
		}
		var out strings.Builder
		fmt.Fprintf(&out, "Loaded %d %s. They are available from your next call:", len(matches), noun)
		for _, tool := range matches {
			loaded = append(loaded, tool.Name)
			line, _, _ := strings.Cut(strings.TrimSpace(tool.Description), "\n")
			fmt.Fprintf(&out, "\n- %s: %s", tool.Name, strings.TrimSuffix(line, "\r"))
		}
		text = out.String()
		control = &durable.ToolControl{AddTools: loaded}
	}
	return durable.ToolExecutionResult{
		Output:  []ai.ToolResultMessageContent{ai.TextContent{Text: text}},
		Details: map[string]any{"loaded": loaded}, HasDetails: true, Control: control,
	}, nil
}

type document struct {
	tool          *durable.ToolRegistration
	names, counts map[string]int
	local         []string
	size          int
}

type match struct {
	tool    *durable.ToolRegistration
	score   float64
	covered int
	exact   bool
}

func rank(tools []*durable.ToolRegistration, query string, limit int) []*durable.ToolRegistration {
	terms := unique(tokenize(query))
	if len(terms) == 0 || limit == 0 {
		return nil
	}
	documents := make([]document, 0, len(tools))
	total := 0
	for _, tool := range tools {
		var parts []string
		appendSchemaText(tool.Parameters, tool.Parameters, &parts, map[string]bool{"#": true})
		tokens := tokenize(tool.Description + " " + strings.Join(parts, " "))
		_, local, found := strings.CutLast(tool.Name, "__")
		if !found {
			local = tool.Name
		}
		documents = append(documents, document{tool, counts(tokenize(tool.Name)), counts(tokens), unique(tokenize(local)), len(tokens)})
		total += len(tokens)
	}
	average := cmp.Or(float64(total)/float64(len(documents)), 1)
	idf := make(map[string]float64, len(terms))
	var bonus float64
	for _, term := range terms {
		frequency := 0
		for _, doc := range documents {
			if doc.names[term] > 0 || doc.counts[term] > 0 {
				frequency++
			}
		}
		idf[term] = math.Log(1 + (float64(len(documents)-frequency)+0.5)/(float64(frequency)+0.5))
		bonus += idf[term]
	}
	exact := normalizedName(query)
	var matches []match
	for _, doc := range documents {
		normalization := 1.2 * (0.25 + 0.75*float64(doc.size)/average)
		var score float64
		covered := 0
		for _, term := range terms {
			count := float64(doc.counts[term])
			weight := count * 2.2 / (count + normalization)
			if doc.names[term] > 0 {
				weight += 3
			}
			if weight > 0 {
				covered++
			}
			score += idf[term] * weight
		}
		if score == 0 {
			continue
		}
		if len(doc.local) > 0 && !slices.ContainsFunc(doc.local, func(term string) bool { return idf[term] == 0 }) {
			score += bonus
		}
		name := normalizedName(doc.tool.Name)
		matches = append(matches, match{doc.tool, score, covered, name == exact || strings.HasSuffix(name, "__"+exact)})
	}
	slices.SortStableFunc(matches, func(a, b match) int {
		if a.exact != b.exact {
			if a.exact {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(b.covered, a.covered), cmp.Compare(b.score, a.score))
	})
	result := make([]*durable.ToolRegistration, 0, min(limit, len(matches)))
	for _, m := range matches[:min(limit, len(matches))] {
		result = append(result, m.tool)
	}
	return result
}

func counts(terms []string) map[string]int {
	counts := make(map[string]int, len(terms))
	for _, term := range terms {
		counts[term]++
	}
	return counts
}

func unique(terms []string) []string {
	seen := map[string]bool{}
	return slices.DeleteFunc(terms, func(term string) bool {
		previous := seen[term]
		seen[term] = true
		return previous
	})
}

var camelBoundary = regexp.MustCompile(`([a-z0-9])([A-Z])`)
var acronymBoundary = regexp.MustCompile(`([A-Z]+)([A-Z][a-z])`)
var asciiWord = regexp.MustCompile(`^[a-z0-9]+$`)
var nonIdentifier = regexp.MustCompile(`[^a-z0-9_$]`)
var stopWords = strings.Fields("a an and are as at be by for from in is it of on or that the this to with")

func normalizedName(name string) string {
	return nonIdentifier.ReplaceAllString(strings.ToLower(strings.TrimSpace(name)), "_")
}

func tokenize(text string) []string {
	text = camelBoundary.ReplaceAllString(norm.NFC.String(text), "$1 $2")
	text = acronymBoundary.ReplaceAllString(text, "$1 $2")
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsMark(r) && !unicode.IsNumber(r)
	})
	words = slices.DeleteFunc(words, func(word string) bool { return slices.Contains(stopWords, word) })
	for i, word := range words {
		if !asciiWord.MatchString(word) {
			continue
		}
		switch {
		case len(word) > 4 && strings.HasSuffix(word, "ies"):
			words[i] = strings.TrimSuffix(word, "ies") + "y"
		case len(word) > 4 && slices.ContainsFunc([]string{"ches", "shes", "sses", "xes", "zes"}, func(suffix string) bool {
			return strings.HasSuffix(word, suffix)
		}):
			words[i] = strings.TrimSuffix(word, "es")
		case len(word) > 3 && strings.HasSuffix(word, "s") && !strings.HasSuffix(word, "ss"):
			words[i] = strings.TrimSuffix(word, "s")
		}
	}
	return words
}

func appendSchemaText(value any, root map[string]any, parts *[]string, seen map[string]bool) {
	schema, ok := value.(map[string]any)
	if !ok {
		return
	}
	if ref, ok := schema["$ref"].(string); ok && strings.HasPrefix(ref, "#/") {
		if pointer, err := url.PathUnescape(ref[1:]); err == nil && !seen[pointer] {
			seen[pointer] = true
			var target any = root
			for member := range strings.SplitSeq(pointer[1:], "/") {
				current, _ := target.(map[string]any)
				member = strings.ReplaceAll(strings.ReplaceAll(member, "~1", "/"), "~0", "~")
				target = current[member]
			}
			appendSchemaText(target, root, parts, seen)
		}
	}
	if description, ok := schema["description"].(string); ok {
		*parts = append(*parts, description)
	}
	if properties, ok := schema["properties"].(map[string]any); ok {
		for name, property := range properties {
			*parts = append(*parts, name)
			appendSchemaText(property, root, parts, seen)
		}
	}
	appendSchemaText(schema["items"], root, parts, seen)
	for _, key := range []string{"anyOf", "oneOf", "allOf"} {
		if variants, ok := schema[key].([]any); ok {
			for _, variant := range variants {
				appendSchemaText(variant, root, parts, seen)
			}
		}
	}
}
