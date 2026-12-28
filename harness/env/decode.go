package env

import (
	"bytes"
	"strings"
	"unicode/utf8"
)

// RangeDecoder implements the WHATWG UTF-8 replacement rules over chunk boundaries.
type RangeDecoder struct {
	tail    [utf8.UTFMax]byte
	pending int
}

func NewRangeDecoder() *RangeDecoder { return &RangeDecoder{} }
func StartsWithBom(data []byte) bool { return bytes.HasPrefix(data, []byte("\xef\xbb\xbf")) }
func (d *RangeDecoder) Decode(chunk []byte) string {
	if d.pending == 0 && utf8.Valid(chunk) {
		return string(chunk)
	}
	if d.pending > 0 {
		chunk = append(bytes.Clone(d.tail[:d.pending]), chunk...)
		d.pending = 0
	}
	var text strings.Builder
	for len(chunk) > 0 {
		if !utf8.FullRune(chunk) {
			d.pending = copy(d.tail[:], chunk)
			break
		}
		r, n := utf8.DecodeRune(chunk)
		if r == utf8.RuneError && n == 1 {
			// TextDecoder groups the valid prefix of an invalid sequence into one replacement.
			for n < len(chunk) && !utf8.FullRune(chunk[:n+1]) {
				n++
			}
		}
		text.WriteRune(r)
		chunk = chunk[n:]
	}
	return text.String()
}
func (d *RangeDecoder) Flush() string {
	if d.pending == 0 {
		return ""
	}
	d.pending = 0
	return "\ufffd"
}

type StreamDecoder struct {
	decoder RangeDecoder
	started bool
}

func NewStreamDecoder() *StreamDecoder          { return &StreamDecoder{} }
func (d *StreamDecoder) Decode(p []byte) string { return d.first(d.decoder.Decode(p)) }
func (d *StreamDecoder) End() string            { return d.first(d.decoder.Flush()) }
func (d *StreamDecoder) first(text string) string {
	if d.started || text == "" {
		return text
	}
	d.started = true
	return strings.TrimPrefix(text, "\ufeff")
}
