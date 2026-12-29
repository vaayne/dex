package harness

import (
	"encoding/json/v2"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/vaayne/dex/harness/durable/delta"
)

// argumentStream reports only completed scalar tokens and visible string
// fragments. The provider's final parse is authoritative at toolcall_end.
type argumentStream struct {
	stack             []argumentFrame
	quoted, key, done bool
	pending           string
	token             strings.Builder
	fragment          strings.Builder
	path              []any
	changes           []delta.Op
	// Go providers need not include a parsed snapshot in a partial. Retain
	// the source for recovery only if another writer clears the generation.
	source            strings.Builder
	committed         bool
	fallback          bool
	deep              strings.Builder
	depth             int
	inString, escaped bool
}

// JSONValue numbers are float64. Do not introduce a rounded integer
// into the preview, including inside a container reported as one value.
// The provider still owns validation and parsing at toolcall_end.
var previewNumbers = json.WithUnmarshalers(json.UnmarshalFunc(func(raw []byte, number *float64) error {
	if err := json.Unmarshal(raw, number); err != nil {
		return err
	}
	if !strings.ContainsAny(string(raw), "eE.") && strconv.FormatFloat(*number, 'f', 0, 64) != string(raw) {
		return fmt.Errorf("inexact integer in tool preview")
	}
	return nil
}))

type argumentFrame struct {
	path  []any
	array bool
	index int
	key   *string
}

func (p *argumentStream) put(value any) []any {
	if len(p.stack) == 0 {
		p.changes = append(p.changes, delta.Op{"s", []any{}, value})
		return nil
	}
	f := &p.stack[len(p.stack)-1]
	if f.array {
		i := f.index
		f.index++
		p.changes = append(p.changes, delta.Op{"p", f.path, i, 0, []any{value}})
		return append(slices.Clip(f.path), i)
	}
	path := append(slices.Clip(f.path), *f.key)
	f.key = nil
	p.changes = append(p.changes, delta.Op{"s", path, value})
	return path
}

// Group pieces of one open string before appending to a Go string.
func (p *argumentStream) finishFragment() {
	if p.fragment.Len() == 0 {
		return
	}
	p.changes = append(p.changes, delta.Op{"a", p.path, p.fragment.String()})
	p.fragment.Reset()
}

func (p *argumentStream) feed(piece string) bool {
	p.source.WriteString(piece)
	input := p.pending + piece
	p.pending = ""
	for len(input) > 0 && !p.done {
		if p.depth > 0 {
			ch := input[0]
			input = input[1:]
			p.deep.WriteByte(ch)
			if p.escaped {
				p.escaped = false
				continue
			}
			if p.inString && ch == '\\' {
				p.escaped = true
				continue
			}
			if ch == '"' {
				p.inString = !p.inString
				continue
			}
			if p.inString {
				continue
			}
			switch ch {
			case '[', '{':
				p.depth++
			case ']', '}':
				p.depth--
				if p.depth == 0 {
					var v any
					if json.Unmarshal([]byte(p.deep.String()), &v, previewNumbers) != nil {
						return false
					}
					p.deep.Reset()
					p.put(v)
				}
			}
			continue
		}
		if p.quoted {
			text, n, closed := argumentText(input)
			if p.key {
				p.token.WriteString(text)
			} else if text != "" {
				p.fragment.WriteString(text)
			}
			input = input[n:]
			if !closed {
				p.pending = strings.Clone(input)
				break
			}
			if p.key {
				p.stack[len(p.stack)-1].key = new(p.token.String())
				p.token.Reset()
			}
			p.finishFragment()
			p.quoted = false
			continue
		}
		ch := input[0]
		if p.token.Len() > 0 {
			if !strings.ContainsRune(" \t\r\n,]}\"", rune(ch)) {
				p.token.WriteByte(ch)
				input = input[1:]
				continue
			}
			var v any
			raw := p.token.String()
			p.token.Reset()
			if json.Unmarshal([]byte(raw), &v, previewNumbers) != nil {
				return false
			}
			p.put(v)
		}
		input = input[1:]
		if strings.ContainsRune(" \t\r\n,:", rune(ch)) {
			continue
		}
		if len(p.stack) == 0 && ch != '{' {
			return false
		}
		key := len(p.stack) > 0 && !p.stack[len(p.stack)-1].array && p.stack[len(p.stack)-1].key == nil
		switch ch {
		case '}', ']':
			if (ch == ']') != p.stack[len(p.stack)-1].array {
				return false
			}
			p.stack = p.stack[:len(p.stack)-1]
			p.done = len(p.stack) == 0
		case '"':
			p.quoted, p.key = true, key
			if !key {
				p.path = p.put("")
			}
		case '[', '{':
			if key {
				return false
			}
			// StreamingJsonParser emits a single value at depth 32.
			if len(p.stack) == 32 {
				p.depth = 1
				p.deep.WriteByte(ch)
				continue
			}
			var value any = map[string]any{}
			if ch == '[' {
				value = []any{}
			}
			path := p.put(value)
			p.stack = append(p.stack, argumentFrame{path: path, array: ch == '['})
		default:
			if key {
				return false
			}
			p.token.WriteByte(ch)
		}
	}
	return true
}

// Leave partial UTF-8, escapes and surrogate pairs for the next piece.
func argumentText(s string) (string, int, bool) {
	var out strings.Builder
	for i := 0; i < len(s); {
		switch s[i] {
		case '"':
			return out.String(), i + 1, true
		case '\\':
			n := 2
			if i+1 < len(s) && s[i+1] == 'u' {
				n = 6
				if i+n <= len(s) {
					code, _ := strconv.ParseUint(s[i+2:i+n], 16, 16)
					if code >= 0xd800 && code <= 0xdbff {
						n = 12
					}
				}
			}
			if i+n > len(s) {
				return out.String(), i, false
			}
			var decoded string
			if json.Unmarshal([]byte(`"`+s[i:i+n]+`"`), &decoded) != nil {
				out.WriteByte('\\')
				i++
				continue
			}
			out.WriteString(decoded)
			i += n
		default:
			if !utf8.FullRuneInString(s[i:]) {
				return out.String(), i, false
			}
			r, n := utf8.DecodeRuneInString(s[i:])
			out.WriteRune(r)
			i += n
		}
	}
	return out.String(), len(s), false
}
