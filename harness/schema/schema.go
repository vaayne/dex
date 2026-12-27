package schema

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	jsonschema "github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
)

type Validator struct {
	schema *jsonschema.Schema
}

func Validate(document map[string]any) error {
	_, err := Compile(document)
	return err
}

func normalizeJSON(value any) (any, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var normalized any
	err = json.Unmarshal(data, &normalized)
	return normalized, err
}

func Compile(document map[string]any) (*Validator, error) {
	if document == nil {
		return &Validator{}, nil
	}
	normalized, err := normalizeJSON(document)
	if err != nil {
		return nil, err
	}
	const location = "https://dex.invalid/schema"
	compiler := jsonschema.NewCompiler()
	compiler.DefaultDraft(jsonschema.Draft2020)
	compiler.UseRegexpEngine(ecmaRegexp)
	compiler.UseLoader(schemaLoader(func(string) (any, error) {
		return nil, errors.New("external schema references are unavailable")
	}))
	if err := compiler.AddResource(location, normalized); err != nil {
		return nil, err
	}
	compiled, err := compiler.Compile(location)
	if err != nil {
		return nil, err
	}
	return &Validator{schema: compiled}, nil
}

func (v *Validator) validateRaw(value any) error {
	if v.schema == nil {
		return nil
	}
	normalized, err := normalizeJSON(value)
	if err != nil {
		return err
	}
	return v.schema.Validate(normalized)
}

func (v *Validator) Validate(value any) error {
	err := v.validateRaw(value)
	if invalid, ok := errors.AsType[*jsonschema.ValidationError](err); ok {
		return errors.New(formatValidationError(invalid))
	}
	return err
}

func (v *Validator) Check(value any) (bool, error) {
	err := v.validateRaw(value)
	if _, invalid := errors.AsType[*jsonschema.ValidationError](err); invalid {
		return false, nil
	}
	return err == nil, err
}

func formatValidationError(err *jsonschema.ValidationError) string {
	var parts []string
	var walk func(e *jsonschema.ValidationError)
	walk = func(e *jsonschema.ValidationError) {
		if len(e.Causes) > 0 {
			for _, cause := range e.Causes {
				walk(cause)
			}
			return
		}
		prefix := strings.Join(e.InstanceLocation, ".")
		if add, ok := e.ErrorKind.(*kind.AdditionalProperties); ok && len(add.Properties) > 0 {
			props := slices.Clone(add.Properties)
			slices.Sort(props)
			for _, prop := range props {
				field := prop
				if prefix != "" {
					field = prefix + "." + prop
				}
				parts = append(parts, field+": unknown field")
			}
			return
		}
		msg := e.Error()
		if prefix != "" {
			parts = append(parts, prefix+": "+msg)
		} else {
			parts = append(parts, msg)
		}
	}
	walk(err)
	if len(parts) == 0 {
		return "Arguments do not match the tool schema."
	}
	return strings.Join(parts, "; ")
}

type schemaLoader func(string) (any, error)

func (load schemaLoader) Load(url string) (any, error) { return load(url) }

type compiledRegexp struct{ *regexp.Regexp }

func (r compiledRegexp) MatchString(s string) bool { return r.Regexp.MatchString(s) }
func (r compiledRegexp) String() string            { return r.Regexp.String() }

// ecmaRegexp rejects Go-only inline flag groups such as (?i) that ECMA-262
// regular expression engines reject.
func ecmaRegexp(pattern string) (jsonschema.Regexp, error) {
	escaped, inClass := false, false
	for i := range len(pattern) {
		c := pattern[i]
		if escaped {
			escaped = false
			continue
		}
		switch c {
		case '\\':
			escaped = true
		case '[':
			inClass = true
		case ']':
			inClass = false
		case '(':
			if !inClass && i+2 < len(pattern) && pattern[i+1] == '?' {
				if next := pattern[i+2]; next != ':' && next != '=' && next != '!' && next != '<' {
					return nil, fmt.Errorf("invalid ECMA-262 regular expression group (?%c", next)
				}
			}
		}
	}
	compiled, err := regexp.Compile(pattern)
	if err != nil {
		return nil, err
	}
	return compiledRegexp{compiled}, nil
}
