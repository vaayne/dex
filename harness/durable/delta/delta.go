package delta

import (
	"fmt"
	"slices"
	"strings"
)

type Op = []any

func Clone(value any) any {
	switch value := value.(type) {
	case map[string]any:
		cloned := make(map[string]any, len(value))
		for k, v := range value {
			cloned[k] = Clone(v)
		}
		return cloned
	case []any:
		cloned := make([]any, len(value))
		for i, v := range value {
			cloned[i] = Clone(v)
		}
		return cloned
	case int:
		return float64(value)
	case int8:
		return float64(value)
	case int16:
		return float64(value)
	case int32:
		return float64(value)
	case int64:
		return float64(value)
	case uint:
		return float64(value)
	case uint8:
		return float64(value)
	case uint16:
		return float64(value)
	case uint32:
		return float64(value)
	case uint64:
		return float64(value)
	case float32:
		return float64(value)
	default:
		return value
	}
}

func Apply(value any, ops []Op) (any, error) {
	return applyAll(value, ops, true)
}

// ApplyOwned applies ops directly to value without cloning value or inserted op payloads.
// Callers must exclusively own both value and ops.
func ApplyOwned(value any, ops []Op) (any, error) {
	return applyAll(value, ops, false)
}

func applyAll(value any, ops []Op, cloneValues bool) (any, error) {
	if cloneValues {
		value = Clone(value)
	}
	for _, op := range ops {
		if len(op) < 2 {
			return nil, fmt.Errorf("invalid delta operation: %v", op)
		}
		path, ok := op[1].([]any)
		if !ok {
			return nil, fmt.Errorf("invalid delta path: %v", op[1])
		}
		var err error
		value, err = apply(value, path, op, cloneValues)
		if err != nil {
			return nil, err
		}
	}
	return value, nil
}

func index(value any) (int, bool) {
	switch value := value.(type) {
	case int:
		return value, value >= 0
	case float64:
		n := int(value)
		return n, n >= 0 && float64(n) == value
	default:
		return 0, false
	}
}

func apply(value any, path []any, op Op, cloneValues bool) (any, error) {
	if len(path) > 0 {
		key := path[0]
		switch node := value.(type) {
		case map[string]any:
			if k, ok := key.(string); ok {
				if len(path) == 1 && len(op) == 2 && op[0] == "d" {
					delete(node, k)
					return node, nil
				}
				next, err := apply(node[k], path[1:], op, cloneValues)
				if err != nil {
					return nil, err
				}
				node[k] = next
				return node, nil
			}
		case []any:
			if i, ok := index(key); ok && i < len(node) {
				next, err := apply(node[i], path[1:], op, cloneValues)
				if err != nil {
					return nil, err
				}
				node[i] = next
				return node, nil
			}
		}
		return nil, fmt.Errorf("invalid delta path component: %v", key)
	}
	if text, ok := value.(string); ok && len(op) == 3 {
		switch op[0] {
		case "a":
			if suffix, ok := op[2].(string); ok {
				return text + suffix, nil
			}
		case "t":
			if n, ok := index(op[2]); ok && n <= len(text) {
				return strings.Clone(text[n:]), nil
			}
		}
	}
	if len(op) == 3 && op[0] == "s" {
		if cloneValues {
			return Clone(op[2]), nil
		}
		return op[2], nil
	}
	if len(op) == 5 && op[0] == "p" {
		list, ok := value.([]any)
		start, validStart := index(op[2])
		count, validCount := index(op[3])
		rawItems := op[4]
		if cloneValues {
			rawItems = Clone(rawItems)
		}
		items, validItems := rawItems.([]any)
		if ok && validStart && validCount && validItems && start <= len(list) && count <= len(list)-start {
			return slices.Replace(list, start, start+count, items...), nil
		}
	}
	return nil, fmt.Errorf("invalid delta operation: %v", op)
}
