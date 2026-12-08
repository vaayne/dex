package engine

import (
	"cmp"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"maps"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"time"
	"unicode/utf8"
)

type AcpField struct {
	Name        string      `json:"name"`
	Type        string      `json:"type"`
	Label       string      `json:"label"`
	Description string      `json:"description,omitempty"`
	Required    bool        `json:"required,omitzero"`
	Choices     []AcpChoice `json:"choices,omitempty"`
	Minimum     *float64    `json:"minimum,omitzero"`
	Maximum     *float64    `json:"maximum,omitzero"`
	MinLength   *int        `json:"minLength,omitzero"`
	MaxLength   *int        `json:"maxLength,omitzero"`
	MinItems    *int        `json:"minItems,omitzero"`
	MaxItems    *int        `json:"maxItems,omitzero"`
	Format      string      `json:"format,omitempty"`
	pattern     *regexp.Regexp
}

type AcpChoice struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

type acpFormSchema struct {
	Type       string                 `json:"type"`
	Title      string                 `json:"title"`
	Properties map[string]acpProperty `json:"properties"`
	Required   []string               `json:"required"`
}

type acpProperty struct {
	AcpField
	Title   string          `json:"title"`
	Pattern string          `json:"pattern"`
	Enum    []string        `json:"enum"`
	OneOf   []acpEnumOption `json:"oneOf"`
	Items   *struct {
		Type  string          `json:"type"`
		Enum  []string        `json:"enum"`
		AnyOf []acpEnumOption `json:"anyOf"`
	} `json:"items"`
}

type acpEnumOption struct {
	Value *string `json:"const"`
	Label string  `json:"title"`
}

func acpChoices(enum []string, titled []acpEnumOption) ([]AcpChoice, bool) {
	if len(enum)+len(titled) == 0 || len(enum)+len(titled) > 64 || len(enum) > 0 && len(titled) > 0 {
		return nil, false
	}
	choices := make([]AcpChoice, 0, len(enum)+len(titled))
	seen := map[string]bool{}
	for _, value := range enum {
		if len(value) > 1024 || seen[value] {
			return nil, false
		}
		seen[value] = true
		choices = append(choices, AcpChoice{Value: value, Label: acpPrefix(value, 256)})
	}
	for _, opt := range titled {
		if opt.Value == nil || len(*opt.Value) > 1024 || seen[*opt.Value] {
			return nil, false
		}
		seen[*opt.Value] = true
		choices = append(choices, AcpChoice{Value: *opt.Value, Label: acpPrefix(cmp.Or(opt.Label, *opt.Value), 256)})
	}
	return choices, true
}

func (s acpFormSchema) fields() ([]AcpField, bool) {
	if s.Type != "object" && s.Type != "" || len(s.Properties) > 32 {
		return nil, false
	}
	for _, key := range s.Required {
		if _, ok := s.Properties[key]; !ok {
			return nil, false
		}
	}
	fields := make([]AcpField, 0, len(s.Properties))
	for _, key := range slices.Sorted(maps.Keys(s.Properties)) {
		p := s.Properties[key]
		field := p.AcpField
		field.Name, field.Label, field.Description = key, acpPrefix(cmp.Or(p.Title, key), 256), acpPrefix(field.Description, 1024)
		field.Required = slices.Contains(s.Required, key)
		if key == "" || len(key) > 256 || !acpValidRange(field.MinLength, field.MaxLength) || !acpValidRange(field.MinItems, field.MaxItems) ||
			field.Minimum != nil && field.Maximum != nil && *field.Minimum > *field.Maximum {
			return nil, false
		}
		var valid bool
		switch field.Type {
		case "string":
			if p.Enum != nil || p.OneOf != nil {
				if field.Choices, valid = acpChoices(p.Enum, p.OneOf); !valid {
					return nil, false
				}
			}
			if p.Pattern != "" {
				pattern, err := regexp.Compile(p.Pattern)
				if err != nil {
					return nil, false
				}
				field.pattern = pattern
			}
		case "array":
			if p.Items == nil || p.Items.Type != "string" && p.Items.Type != "" ||
				(p.Items.Type == "string") != (p.Items.Enum != nil) {
				return nil, false
			}
			if field.Choices, valid = acpChoices(p.Items.Enum, p.Items.AnyOf); !valid {
				return nil, false
			}
		case "boolean", "number", "integer":
		default:
			return nil, false
		}
		fields = append(fields, field)
	}
	return fields, true
}

func acpValidRange(minimum, maximum *int) bool {
	return (minimum == nil || *minimum >= 0) && (maximum == nil || *maximum >= 0) &&
		(minimum == nil || maximum == nil || *minimum <= *maximum)
}

func acpWithin[T ~int | ~float64](value T, minValue, maxValue *T) bool {
	return (minValue == nil || value >= *minValue) && (maxValue == nil || value <= *maxValue)
}

func validAcpAnswers(fields []AcpField, answers map[string]jsontext.Value) bool {
	if answers == nil || len(answers) > len(fields) {
		return false
	}
	matched := 0
	for _, field := range fields {
		raw, present := answers[field.Name]
		if !present {
			if field.Required {
				return false
			}
			continue
		}
		if !field.validAnswer(raw) {
			return false
		}
		matched++
	}
	return matched == len(answers)
}

func (f AcpField) validAnswer(raw jsontext.Value) bool {
	choice := func(value string) bool {
		return len(f.Choices) == 0 || slices.ContainsFunc(f.Choices, func(c AcpChoice) bool { return c.Value == value })
	}
	switch f.Type {
	case "string":
		var value string
		return raw.Kind() == '"' && json.Unmarshal(raw, &value) == nil && choice(value) &&
			acpWithin(utf8.RuneCountInString(value), f.MinLength, f.MaxLength) &&
			(f.pattern == nil || f.pattern.MatchString(value)) && validAcpStringFormat(value, f.Format)
	case "boolean":
		return raw.Kind() == 't' || raw.Kind() == 'f'
	case "number":
		var number float64
		return raw.Kind() == '0' && json.Unmarshal(raw, &number) == nil && acpWithin(number, f.Minimum, f.Maximum)
	case "integer":
		var integer int64
		// The browser cannot represent larger integers exactly.
		const safeInteger = 1<<53 - 1
		return raw.Kind() == '0' && json.Unmarshal(raw, &integer) == nil &&
			integer >= -safeInteger && integer <= safeInteger && acpWithin(float64(integer), f.Minimum, f.Maximum)
	case "array":
		var values []jsontext.Value
		if raw.Kind() != '[' || json.Unmarshal(raw, &values) != nil || !acpWithin(len(values), f.MinItems, f.MaxItems) {
			return false
		}
		seen := map[string]bool{}
		for _, item := range values {
			var value string
			if item.Kind() != '"' || json.Unmarshal(item, &value) != nil || seen[value] || !choice(value) {
				return false
			}
			seen[value] = true
		}
		return true
	}
	return false
}

func validAcpStringFormat(value, format string) bool {
	switch format {
	case "uri":
		u, err := url.ParseRequestURI(value)
		return err == nil && u.IsAbs()
	case "email":
		address, err := mail.ParseAddress(value)
		return err == nil && address.Address == value
	case "date":
		_, err := time.Parse(time.DateOnly, value)
		return err == nil
	case "date-time":
		_, err := time.Parse(time.RFC3339, value)
		return err == nil
	default:
		return true // Unknown formats are annotations.
	}
}
