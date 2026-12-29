package durable

import (
	"reflect"
	"testing"
)

// Detach lowers text edits to sets for v4 storage, so exercise raw Chord
// batches here before checking the persisted representation in SQLite.
func TestPendingLeafBatches(t *testing.T) {
	t.Parallel()
	path := []any{"text"}
	a := Op{"a", path, "a"}
	b := Op{"a", path, "b"}
	set := Op{"s", path, "x"}
	flag := Op{"s", path, true}
	for _, tc := range []struct {
		first Op
		next  []Op
		want  []Op
	}{
		{a, []Op{b}, []Op{{"a", path, "ab"}}},
		{set, []Op{b}, []Op{{"s", path, "xb"}}},
		{a, []Op{set}, []Op{set}},
		{flag, []Op{a, b}, []Op{flag, {"a", path, "ab"}}},
	} {
		h := heldDeferred{content: DocumentContent{Kind: ContentDelta, Ops: []Op{tc.first}}}
		h.merge(StoredDocument{}, DocumentContent{Kind: ContentDelta, Ops: tc.next})
		if !reflect.DeepEqual(h.content.Ops, tc.want) {
			t.Errorf("%v then %v: got %v, want %v", tc.first, tc.next, h.content.Ops, tc.want)
		}
	}
}
