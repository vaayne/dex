package harness

import (
	"context"
	"slices"

	"github.com/vaayne/dex/internal/durable"
)

// OrderedMap preserves the position of a key when its value is replaced.
type OrderedMap[V any] struct {
	keys   []string
	values map[string]V
}

func NewOrderedMap[V any]() *OrderedMap[V] {
	return &OrderedMap[V]{values: make(map[string]V)}
}

func (m *OrderedMap[V]) Set(key string, value V) {
	if _, ok := m.values[key]; !ok {
		m.keys = append(m.keys, key)
	}
	m.values[key] = value
}

func (m *OrderedMap[V]) Get(key string) (V, bool) {
	value, ok := m.values[key]
	return value, ok
}

func (m *OrderedMap[V]) Delete(key string) {
	if index := slices.Index(m.keys, key); index >= 0 {
		m.keys = slices.Delete(m.keys, index, index+1)
		delete(m.values, key)
	}
}

func (m *OrderedMap[V]) Keys() []string { return slices.Clone(m.keys) }

func (m *OrderedMap[V]) Values() []V {
	values := make([]V, 0, len(m.keys))
	for _, key := range m.keys {
		values = append(values, m.values[key])
	}
	return values
}

type SectionOptions struct{ Tag *bool }

func Section(key string, render func(context.Context, durable.PromptInput) (*string, error), options ...SectionOptions) *durable.PromptSection {
	result := &durable.PromptSection{Key: key, Render: render}
	if len(options) > 0 {
		result.Tag = options[0].Tag
	}
	return result
}

// RenderSections keeps the previous text of a section if its renderer fails.
func RenderSections(ctx context.Context, sections []*durable.PromptSection, input durable.PromptInput, shown *OrderedMap[string], report func(error, *durable.PromptSection)) (*OrderedMap[string], error) {
	out := NewOrderedMap[string]()
	for _, section := range sections {
		text, err := section.Render(ctx, input)
		if err != nil {
			if ctx.Err() != nil {
				return nil, err
			}
			if report != nil {
				report(err, section)
			}
			if previous, ok := shown.Get(section.Key); ok {
				out.Set(section.Key, previous)
			}
			continue
		}
		if text == nil {
			continue
		}
		value := *text
		if section.Tag == nil || *section.Tag {
			value = "<" + section.Key + ">\n" + value + "\n</" + section.Key + ">"
		}
		out.Set(section.Key, value)
	}
	return out, nil
}
