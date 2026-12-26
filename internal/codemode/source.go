package codemode

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"strings"
)

const CodemodeSourceGrammar = `start: options_source | plain_source
options_source: OPTIONS_LINE NEWLINE SOURCE
plain_source: SOURCE

OPTIONS_LINE: /[ \t]*\/\/ @options:[^\r\n]*/
NEWLINE: /\r?\n/
SOURCE: /[\s\S]+/
`

type SourceOptions struct {
	MaxOutputTokens *int64
	TimeoutMs       *int64
}

type ParsedSource struct {
	Code    string
	Options SourceOptions
}

func ParseCodemodeSource(input string) (ParsedSource, error) {
	const prefix = "// @options:"
	if strings.TrimSpace(input) == "" {
		return ParsedSource{}, errors.New("expected non-empty JavaScript source")
	}
	first, rest, _ := strings.Cut(input, "\n")
	lineNumber := 1
	for line := range strings.SplitSeq(rest, "\n") {
		lineNumber++
		if strings.HasPrefix(strings.TrimSpace(line), prefix) {
			return ParsedSource{}, fmt.Errorf("the %s line must be the first line of the input; found one on line %d", prefix, lineNumber)
		}
	}
	directive, ok := strings.CutPrefix(strings.TrimSpace(first), prefix)
	if !ok {
		return ParsedSource{Code: input}, nil
	}
	if strings.TrimSpace(rest) == "" {
		return ParsedSource{}, errors.New("the @options line must be followed by JavaScript source on subsequent lines")
	}
	var fields map[string]jsontext.Value
	if err := json.Unmarshal([]byte(directive), &fields, jsontext.AllowDuplicateNames(true)); err != nil || fields == nil {
		return ParsedSource{}, errors.New("@options must be a JSON object with supported fields `max_output_tokens` and `timeout_ms`")
	}
	parsed := ParsedSource{Code: "\n" + rest}
	for name, raw := range fields {
		var n float64
		number := raw.Kind() == '0' && json.Unmarshal(raw, &n) == nil && n == math.Trunc(n)
		switch name {
		case "max_output_tokens":
			if !number || n < 0 || n > (1<<53)-1 {
				return ParsedSource{}, errors.New("@options field `max_output_tokens` must be a non-negative safe integer")
			}
			parsed.Options.MaxOutputTokens = new(int64(n))
		case "timeout_ms":
			if !number || n <= 0 || n > math.MaxInt32 {
				return ParsedSource{}, errors.New("@options field `timeout_ms` must be a positive integer up to 2147483647")
			}
			parsed.Options.TimeoutMs = new(int64(n))
		default:
			return ParsedSource{}, fmt.Errorf("@options only supports `max_output_tokens` and `timeout_ms`; got `%s`", name)
		}
	}
	return parsed, nil
}

func ToCodemodeIdentifier(name string) string {
	var result strings.Builder
	for _, c := range name {
		if c == '_' || c == '$' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || result.Len() > 0 && c >= '0' && c <= '9' {
			result.WriteRune(c)
		} else {
			result.WriteByte('_')
		}
	}
	if result.Len() == 0 {
		return "_"
	}
	return result.String()
}
