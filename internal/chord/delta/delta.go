package delta

import (
	"fmt"
	"slices"
	"unicode/utf16"
)

type Op = []any

func JSONObjectOf(pairs ...any) map[string]any {
	object := make(map[string]any, len(pairs)/2)
	for i := 0; i < len(pairs); i += 2 {
		if key, ok := pairs[i].(string); ok {
			object[key] = pairs[i+1]
		}
	}
	return object
}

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
	default:
		return value
	}
}

func Apply(value any, ops []Op) (any, error) {
	value = Clone(value)
	for _, op := range ops {
		if len(op) == 2 && op[0] == "r" {
			value = Clone(op[1])
			continue
		}
		if len(op) < 2 {
			return nil, fmt.Errorf("invalid delta operation: %v", op)
		}
		path, ok := op[1].([]any)
		if !ok {
			return nil, fmt.Errorf("invalid delta path: %v", op[1])
		}
		var err error
		value, err = apply(value, path, op)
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

func apply(value any, path []any, op Op) (any, error) {
	if len(path) > 0 {
		key := path[0]
		switch node := value.(type) {
		case map[string]any:
			if k, ok := key.(string); ok {
				if len(path) == 1 && len(op) == 2 && op[0] == "d" {
					delete(node, k)
					return node, nil
				}
				next, err := apply(node[k], path[1:], op)
				if err != nil {
					return nil, err
				}
				node[k] = next
				return node, nil
			}
		case []any:
			if i, ok := index(key); ok && i < len(node) {
				next, err := apply(node[i], path[1:], op)
				if err != nil {
					return nil, err
				}
				node[i] = next
				return node, nil
			}
		}
		return nil, fmt.Errorf("invalid delta path component: %v", key)
	}
	if len(op) == 3 {
		switch op[0] {
		case "s":
			return Clone(op[2]), nil
		case "a":
			s, ok := value.(string)
			tail, valid := op[2].(string)
			if ok && valid {
				return s + tail, nil
			}
		case "t":
			s, ok := value.(string)
			n, valid := index(op[2])
			if ok && valid {
				units := utf16.Encode([]rune(s))
				if n <= len(units) {
					return string(utf16.Decode(units[:n])), nil
				}
			}
		case "m":
			list, ok := value.([]any)
			permutation, valid := op[2].([]any)
			if ok && valid && len(list) == len(permutation) {
				reordered := make([]any, len(list))
				seen := make([]bool, len(list))
				for j, item := range permutation {
					i, ok := index(item)
					if !ok || i >= len(list) || seen[i] {
						return nil, fmt.Errorf("invalid delta permutation: %v", permutation)
					}
					seen[i] = true
					reordered[j] = list[i]
				}
				return reordered, nil
			}
		}
	}
	if len(op) == 5 && op[0] == "p" {
		list, ok := value.([]any)
		start, validStart := index(op[2])
		count, validCount := index(op[3])
		items, validItems := Clone(op[4]).([]any)
		if ok && validStart && validCount && validItems && start <= len(list) && count <= len(list)-start {
			return slices.Replace(list, start, start+count, items...), nil
		}
	}
	return nil, fmt.Errorf("invalid delta operation: %v", op)
}
