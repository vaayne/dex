package delta

import (
	"fmt"
	"slices"
)

type changeSet struct {
	value any
	ops   []Op
	text  map[int]string
}

// Object is a mutable view of a JSON object in one transaction.
type Object struct {
	changes *changeSet
	path    []any
}

func NewObject(value map[string]any) *Object {
	return &Object{changes: &changeSet{value: Clone(value)}}
}

func (o *Object) current() map[string]any {
	value, _ := valueAt(o.changes.value, o.path).(map[string]any)
	return value
}

func (o *Object) Snapshot() map[string]any {
	cloned, _ := Clone(o.current()).(map[string]any)
	return cloned
}

func (o *Object) Ops() []Op {
	out := make([]Op, len(o.changes.ops))
	for i, op := range o.changes.ops {
		cloned, _ := Clone(op).([]any)
		out[i] = cloned
	}
	return out
}

// Detach returns the object's owned root value and accumulated ops without cloning.
// Callers must not use the Object after Detach.
func (o *Object) Detach() (map[string]any, []Op) {
	value, _ := o.changes.value.(map[string]any)
	ops := o.changes.ops
	// pi.live v4 readers only know s/d/p. Capture the leaf at the time
	// of each edit, before a later splice can move or remove its path.
	for i, text := range o.changes.text {
		ops[i] = Op{"s", ops[i][1], text}
	}
	o.changes.text = nil
	o.changes.value = nil
	o.changes.ops = nil
	return value, ops
}

func (o *Object) Get(key string) any { return Clone(o.current()[key]) }

func (o *Object) Has(key string) bool {
	_, exists := o.current()[key]
	return exists
}

func (o *Object) Set(key string, value any) error {
	return o.changes.change(Op{"s", extend(o.path, key), Clone(value)})
}

func (o *Object) Delete(key string) error {
	if !o.Has(key) {
		return nil
	}
	return o.changes.change(Op{"d", extend(o.path, key)})
}

func (o *Object) Object(key string) *Object {
	return &Object{changes: o.changes, path: extend(o.path, key)}
}

func (o *Object) Array(key string) *Array {
	return &Array{changes: o.changes, path: extend(o.path, key)}
}

type Array struct {
	changes *changeSet
	path    []any
}

func (a *Array) Object(index int) *Object {
	return &Object{changes: a.changes, path: extend(a.path, index)}
}

func (a *Array) Len() int {
	value, _ := valueAt(a.changes.value, a.path).([]any)
	return len(value)
}

func (a *Array) Push(values ...any) (int, error) {
	return a.Splice(a.Len(), 0, values...)
}

func (a *Array) Splice(index, count int, values ...any) (int, error) {
	if len(values) == 0 && count == 0 {
		return a.Len(), nil
	}
	if err := a.changes.change(Op{"p", a.path, index, count, Clone(values)}); err != nil {
		return 0, err
	}
	return a.Len(), nil
}

func (c *changeSet) change(op Op) error {
	path, ok := op[1].([]any)
	if !ok {
		return fmt.Errorf("change document: invalid delta path: %v", op[1])
	}
	// Mutate c.value in place (it is owned by changeSet), but clone the leaf from op so
	// subsequent in-place mutations to c.value cannot retroactively mutate c.ops.
	value, err := apply(c.value, path, op, true)
	if err != nil {
		return fmt.Errorf("change document: %w", err)
	}
	c.value = value
	if op[0] == "a" || op[0] == "t" {
		if c.text == nil {
			c.text = make(map[int]string)
		}
		text, _ := valueAt(value, path).(string)
		c.text[len(c.ops)] = text
	}
	c.ops = append(c.ops, op)
	return nil
}

func extend(path []any, step any) []any {
	return append(slices.Clip(path), step)
}

func valueAt(value any, path []any) any {
	for _, step := range path {
		switch node := value.(type) {
		case map[string]any:
			key, ok := step.(string)
			if !ok {
				return nil
			}
			value = node[key]
		case []any:
			i, ok := index(step)
			if !ok || i >= len(node) {
				return nil
			}
			value = node[i]
		default:
			return nil
		}
	}
	return value
}
