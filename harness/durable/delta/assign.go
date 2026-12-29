package delta

import (
	"fmt"
	"slices"
	"strings"
)

// Plan describes the leaves supplied by a stream since its previous commit.
type Plan struct {
	Append string
	Keep   bool
	Fields map[any]Plan
}

// Assign changes only the leaves that differ. Array edits use splice so
// readers that only support object deletion can replay them too.
func (o *Object) Assign(key string, value any, plan Plan) error {
	path := extend(o.path, key)
	return o.changes.assign(path, o.current()[key], value, o.Has(key), plan)
}

func (c *changeSet) assign(path []any, old, value any, exists bool, plan Plan) error {
	if plan.Keep {
		return nil
	}
	switch v := value.(type) {
	case map[string]any:
		if obj, ok := old.(map[string]any); ok {
			for k := range obj {
				if _, present := v[k]; !present {
					if err := c.change(Op{"d", extend(path, k)}); err != nil {
						return err
					}
				}
			}
			for k, child := range v {
				prev, found := obj[k]
				if err := c.assign(extend(path, k), prev, child, found, plan.Fields[k]); err != nil {
					return err
				}
			}
			return nil
		}
	case []any:
		if a, ok := old.([]any); ok {
			for i := range min(len(a), len(v)) {
				if err := c.assign(extend(path, i), a[i], v[i], true, plan.Fields[i]); err != nil {
					return err
				}
			}
			n := min(len(a), len(v))
			if len(a) != len(v) {
				return c.change(Op{"p", path, n, len(a) - n, Clone(v[n:])})
			}
			return nil
		}
	case string:
		if before, ok := old.(string); ok {
			if plan.Append != "" && len(before)+len(plan.Append) == len(v) {
				return c.change(Op{"a", path, plan.Append})
			}
			if before == v {
				return nil
			}
			if strings.HasPrefix(v, before) {
				return c.change(Op{"a", path, strings.Clone(v[len(before):])})
			}
			if n := overlap(before, v); n > 0 {
				if err := c.change(Op{"t", path, len(before) - n}); err != nil {
					return err
				}
				if len(v) > n {
					return c.change(Op{"a", path, strings.Clone(v[n:])})
				}
				return nil
			}
		}
	default:
		if exists && old == value {
			return nil
		}
	}
	return c.change(Op{"s", path, Clone(value)})
}

// Chord limits the search for shared output in a sliding window. Go
// strings and the output buffer use byte offsets.
func overlap(before, after string) int {
	if before == "" || after == "" {
		return 0
	}
	tail := before[max(0, len(before)-65536):]
	for _, size := range []int{min(64, len(after)), 1} {
		rest := tail
		for range 8 {
			i := strings.Index(rest, after[:size])
			if i < 0 {
				break
			}
			if strings.HasPrefix(after, rest[i:]) {
				return len(rest) - i
			}
			rest = rest[i+1:]
		}
	}
	return 0
}

// ApplyAt replays a stream's relative changes in the current transaction.
func (o *Object) ApplyAt(prefix []any, ops []Op) error {
	for _, op := range ops {
		if len(op) < 2 {
			return fmt.Errorf("invalid stream operation")
		}
		path, ok := op[1].([]any)
		if !ok {
			return fmt.Errorf("invalid stream path")
		}
		next := slices.Clone(op)
		next[1] = slices.Concat(o.path, prefix, path)
		if err := o.changes.change(next); err != nil {
			return err
		}
	}
	return nil
}
