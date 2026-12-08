package engine

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"regexp"
	"strings"
)

var jsonStringLiteral = regexp.MustCompile(`"(?:[^"\\\x00-\x1f]|\\[^\r\n])*"`)

func maskJSONOrText(text string, mask func(string) string) string {
	if masked, err := maskJSONTokens(text, mask, true); err == nil {
		return masked
	}
	text = jsonStringLiteral.ReplaceAllStringFunc(text, func(literal string) string {
		var value string
		if json.Unmarshal([]byte(literal), &value) != nil {
			return literal
		}
		masked := mask(value)
		if masked == value {
			return literal
		}
		encoded, _ := json.Marshal(masked)
		return string(encoded)
	})
	return mask(text)
}

// Mask decoded strings first because JSON escapes can hide a secret.
func maskJSONTokens(text string, mask func(string) string, maskScalars bool) (string, error) {
	// Two different keys can get the same mask. Mask both values anyway.
	duplicates := jsontext.AllowDuplicateNames(true)
	dec := jsontext.NewDecoder(strings.NewReader(text), duplicates)
	var out strings.Builder
	enc := jsontext.NewEncoder(&out, duplicates)
	changed := false
	for {
		token, err := dec.ReadToken()
		if err != nil {
			return "", err
		}
		switch token.Kind() {
		case jsontext.KindString, jsontext.KindNumber, jsontext.KindTrue, jsontext.KindFalse, jsontext.KindNull:
			value := token.String()
			// Keep user MCP JSON valid for the next masking boundary. Platform results must keep their types.
			if masked := mask(value); masked != value && (maskScalars || token.Kind() == jsontext.KindString) {
				token = jsontext.String(masked)
				changed = true
			}
		case jsontext.KindInvalid, jsontext.KindBeginObject, jsontext.KindEndObject, jsontext.KindBeginArray, jsontext.KindEndArray:
			// Keep object and array boundaries unchanged.
		}
		if err := enc.WriteToken(token); err != nil {
			return "", err
		}
		if dec.StackDepth() == 0 {
			break
		}
	}
	if _, err := dec.ReadToken(); !errors.Is(err, io.EOF) {
		return "", errors.New("expected one JSON value")
	}
	if changed {
		text = strings.TrimSuffix(out.String(), "\n")
	}
	// Match secrets that occur outside string tokens, such as numbers.
	return mask(text), nil
}
