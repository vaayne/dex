package env

import (
	"bytes"
	"errors"
)

const maxSafeInteger = 1<<53 - 1

// LineScanner measures the decoded text of a line range without keeping the file in memory.
type LineScanner struct {
	start, end        int64
	result            LineScan
	offset, lineStart int64
	head              []byte
	bom               bool
	selection, first  RangeDecoder
}

func NewLineScanner(start int64, end *int64) (*LineScanner, error) {
	limit := int64(maxSafeInteger + 1)
	if start < 0 || start > maxSafeInteger || end != nil && (*end <= start || *end > maxSafeInteger) {
		return nil, errors.New("invalid line range")
	}
	if end != nil {
		limit = *end
	}
	return &LineScanner{start: start, end: limit, head: make([]byte, 0, 3)}, nil
}
func (s *LineScanner) Push(data []byte) {
	if s.head != nil {
		n := min(3-len(s.head), len(data))
		s.head = append(s.head, data[:n]...)
		if len(s.head) < 3 {
			return
		}
		s.releaseHead()
		data = data[n:]
	}
	s.scan(data)
}
func (s *LineScanner) releaseHead() {
	head := s.head
	s.head = nil
	s.bom = StartsWithBom(head)
	s.scan(head)
}
func (s *LineScanner) scan(data []byte) {
	for len(data) > 0 {
		before, after, newline := bytes.Cut(data, []byte{'\n'})
		s.feed(before)
		if !newline {
			break
		}
		count := s.result.Newlines
		if count == s.start {
			s.result.FirstLineEnd = s.offset
		}
		if count == s.end-1 {
			s.result.End = s.offset
		}
		if count >= s.start && count < s.end-1 {
			s.result.SelectedBytes += int64(len(s.selection.Decode([]byte{'\n'})))
		}
		s.offset++
		s.lineStart = s.offset
		s.result.Newlines++
		if s.result.Newlines == s.start {
			s.result.Start = s.offset
		}
		if s.result.Newlines == s.end-1 {
			s.result.LastLineStart = s.offset
		}
		data = after
	}
}
func (s *LineScanner) feed(data []byte) {
	start := s.offset
	s.offset += int64(len(data))
	if s.bom && start < 3 {
		data = data[min(int64(len(data)), 3-start):]
	}
	line := s.result.Newlines
	if line >= s.start && line < s.end {
		s.result.SelectedBytes += int64(len(s.selection.Decode(data)))
	}
	if line == s.start {
		s.result.FirstLineBytes += int64(len(s.first.Decode(data)))
	}
}
func (s *LineScanner) Finish() LineScan {
	if s.head != nil {
		s.releaseHead()
	}
	result := s.result
	result.FirstLineBytes += int64(len(s.first.Flush()))
	result.SelectedBytes += int64(len(s.selection.Flush()))
	if result.Newlines < s.start {
		result.Start = s.offset
	}
	if result.Newlines <= s.start {
		result.FirstLineEnd = s.offset
	}
	if result.Newlines < s.end {
		result.End, result.LastLineStart = s.offset, s.lineStart
	}
	if result.Newlines < s.start {
		result.LastLineStart = s.offset
	}
	return result
}
