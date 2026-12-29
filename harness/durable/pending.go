package durable

import (
	"encoding/json/v2"
	"slices"
)

// As in Chord PendingOps, keep the first batch intact until a second
// arrives. Replacing a primitive cannot move a sibling. A structural
// change can move any indexed path, so forget the whole index.
func (h *heldDeferred) merge(doc StoredDocument, next DocumentContent) {
	prev := h.content
	doc.DeltasSinceBase = h.doc.DeltasSinceBase
	h.doc = doc
	if prev.Kind == ContentDelta && next.Kind == ContentDelta && prev.Version == next.Version {
		if h.leaves == nil {
			h.leaves = make(map[string]int)
			h.content.Ops = nil
			if !h.fold(prev.Ops) {
				h.replace()
				return
			}
		}
		if h.fold(next.Ops) {
			return
		}
	}
	h.replace()
}

func (h *heldDeferred) replace() {
	h.doc.DeltasSinceBase = 0
	h.content = DocumentContent{Kind: ContentBase, Version: h.doc.Version, Value: h.doc.Value}
	h.leaves = nil
}

func (h *heldDeferred) fold(ops []Op) bool {
	const maxPendingOps = 10_000
	for _, op := range ops {
		leaf := op[0] == "a"
		if op[0] == "s" {
			switch op[2].(type) {
			case nil, string, bool, float64:
				leaf = true
			}
		}
		if leaf {
			path, err := json.Marshal(op[1])
			if err != nil {
				return false
			}
			key := string(path)
			if i, ok := h.leaves[key]; ok {
				prev := h.content.Ops[i]
				if op[0] == "s" {
					h.content.Ops[i] = op
					continue
				}
				suffix, isString := op[2].(string)
				if text, ok := prev[2].(string); ok && isString {
					h.content.Ops[i] = Op{prev[0], prev[1], text + suffix}
					continue
				}
			}
			h.leaves[key] = len(h.content.Ops)
		} else {
			clear(h.leaves)
		}
		h.content.Ops = append(h.content.Ops, op)
		if len(h.content.Ops) > maxPendingOps {
			return false
		}
	}
	return true
}

// A stored commit includes held updates to the documents it reads or
// changes, under the same receipt. Other documents keep their deadline.
func (s *Session) takeTouched(batch *sessionBatch, docs []*heldDocument) {
	for _, doc := range docs {
		key := addressIdentity(doc.address)
		h := s.held[key]
		if h == nil {
			continue
		}
		delete(s.held, key)
		if own, ok := batch.docs[key]; ok {
			for i, w := range batch.writes {
				if change, ok := w.(DocumentChangeWrite); ok && change.ID == h.doc.Record.ID {
					h.merge(own, change.Content)
					change.Content = h.content
					batch.writes[i] = change
					batch.docs[key] = h.doc
					break
				}
			}
		} else {
			batch.writes = append(batch.writes, DocumentChangeWrite{ID: h.doc.Record.ID, Content: h.content})
			s.putCached(key, h.doc)
		}
	}
	s.heldOrder = slices.DeleteFunc(s.heldOrder, func(k documentIdentity) bool { return s.held[k] == nil })
	if len(s.held) == 0 {
		s.stopDeadline()
	}
}
