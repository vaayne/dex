package output

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

const ProgressBytesPerSecond = 128 * 1024

type Limits struct {
	MaxBytes int
	MaxLines int
	Retain   string
}
type Skip struct {
	Bytes, Newlines int
	EndsWithNewline bool
}
type Snapshot struct {
	Text         string
	DroppedBytes int
	DroppedLines int
}

type Buffer struct {
	limits Limits
	value  Snapshot
}

func NewOutputBuffer(limits Limits) *Buffer { return &Buffer{limits: limits} }
func (b *Buffer) Snapshot() Snapshot        { return b.value }

func (b *Buffer) Push(value any, skip *Skip) (Snapshot, error) {
	var text string
	switch value := value.(type) {
	case string:
		text = value
	case []byte:
		text = string(value)
	default:
		return b.value, fmt.Errorf("invalid output type %T", value)
	}
	if skip != nil {
		b.value.DroppedBytes += skip.Bytes
		b.value.DroppedLines += skip.Newlines
	}
	if b.limits.Retain == "head" && b.value.DroppedBytes > 0 {
		b.drop(text)
		return b.value, nil
	}
	if skip != nil && skip.Bytes > 0 && b.limits.Retain == "tail" {
		b.drop(b.value.Text)
		b.value.Text = ""
	}
	text = b.value.Text + text
	lines := strings.Count(text, "\n")
	if len(text) > 0 && text[len(text)-1] != '\n' {
		lines++
	}
	switch b.limits.Retain {
	case "tail":
		at := max(0, len(text)-b.limits.MaxBytes)
		for index := 0; lines > b.limits.MaxLines; lines-- {
			next := strings.IndexByte(text[index:], '\n')
			if next < 0 {
				at = len(text)
				break
			}
			index += next + 1
			at = max(at, index)
		}
		for at < len(text) && !utf8.RuneStart(text[at]) {
			at++
		}
		b.drop(text[:at])
		b.value.Text = text[at:]
	default:
		end := min(len(text), b.limits.MaxBytes)
		if lines > b.limits.MaxLines {
			at := 0
			for range b.limits.MaxLines {
				at += strings.IndexByte(text[at:], '\n') + 1
			}
			end = min(end, at)
		}
		for end > 0 && end < len(text) && !utf8.RuneStart(text[end]) {
			end--
		}
		b.drop(text[end:])
		b.value.Text = text[:end]
	}
	return b.value, nil
}

func (b *Buffer) drop(text string) {
	b.value.DroppedBytes += len(text)
	b.value.DroppedLines += strings.Count(text, "\n")
}
