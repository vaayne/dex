package markdown

import "unicode/utf8"

// Pack keeps complete blocks together when possible. Encode owns the platform
// limits and measures the final payload, including all generated wrappers.
func (doc *Document) Pack[T any](sections []Section, visible *VisibleLinks, limit int, encode func([]Fragment) (T, bool)) []T {
	var out []T
	var part []Fragment
	var current T
	flush := func() {
		if len(part) != 0 {
			out = append(out, current)
			part = part[:0]
		}
	}
	consume := func(s Section) {
		for start := 0; start < len(s.Body); {
			try := func(base []Fragment, end int) (T, bool) {
				if end-start > limit {
					var zero T
					return zero, false
				}
				return encode(append(base, Fragment{s, start, end}))
			}
			split := func(base []Fragment) int {
				return doc.SectionEnd(s, start, limit, func(end int) bool { _, ok := try(base, end); return ok })
			}
			end := len(s.Body)
			next, ok := try(part, end)
			tail := len(part)
			if !ok && !s.KeepsWithNext() {
				for tail > 0 && part[tail-1].Section.KeepsWithNext() {
					tail--
				}
				if tail > 0 && tail < len(part) {
					base := part[tail:len(part):len(part)]
					next, ok = try(base, end)
					if !ok {
						end = split(base)
						if end > start {
							next, ok = try(base, end)
						}
					}
					if ok {
						prefix, valid := encode(part[:tail])
						if valid {
							out = append(out, prefix)
							part = part[tail:]
						} else {
							ok = false
						}
					}
				}
			}
			if !ok && len(part) != 0 && !part[len(part)-1].Section.KeepsWithNext() {
				if _, alone := try(nil, len(s.Body)); alone {
					flush()
					continue
				}
			}
			if !ok {
				end = split(part)
				if end > start {
					next, ok = try(part, end)
				}
				if !ok && len(part) != 0 {
					flush()
					continue
				}
				if !ok && !s.Literal {
					s, start = doc.LiteralRemainder(s, start, visible), 0
					continue
				}
				if !ok {
					// Both platforms accept a single unwrapped rune.
					_, width := utf8.DecodeRuneInString(s.Body[start:])
					end = start + width
					next, _ = try(nil, end)
				}
			}
			part = append(part, Fragment{s, start, end})
			current, start = next, end
			if start < len(s.Body) {
				flush()
			}
		}
	}
	for _, s := range sections {
		consume(s)
	}
	for _, entry := range visible.Entries() {
		consume(Section{Body: entry, Kind: KindParagraph, Literal: true})
	}
	flush()
	return out
}
