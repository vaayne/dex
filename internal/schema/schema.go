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

type UnresolvedRefs uint8

const UnresolvedRefsReject UnresolvedRefs = 0

type CompileOptions struct {
	UnresolvedRefs UnresolvedRefs
}

type Validator struct {
	schema *jsonschema.Schema
}

func Validate(document map[string]any) error {
	_, err := Compile(document, CompileOptions{})
	return err
}

func Compile(document map[string]any, _ CompileOptions) (*Validator, error) {
	if document == nil {
		return &Validator{}, nil
	}
	data, err := json.Marshal(document)
	if err != nil {
		return nil, err
	}
	var normalized any
	if err := json.Unmarshal(data, &normalized); err != nil {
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

func (v *Validator) Validate(value any) error {
	if v.schema == nil {
		return nil
	}
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	var normalized any
	if err := json.Unmarshal(data, &normalized); err != nil {
		return err
	}
	err = v.schema.Validate(normalized)
	if invalid, ok := errors.AsType[*jsonschema.ValidationError](err); ok {
		return errors.New(formatValidationError(invalid))
	}
	return err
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

func (v *Validator) Check(value any) (bool, error) {
	if v.schema == nil {
		return true, nil
	}
	data, err := json.Marshal(value)
	if err != nil {
		return false, err
	}
	var normalized any
	if err := json.Unmarshal(data, &normalized); err != nil {
		return false, err
	}
	err = v.schema.Validate(normalized)
	if _, invalid := errors.AsType[*jsonschema.ValidationError](err); invalid {
		return false, nil
	}
	return err == nil, err
}

type schemaLoader func(string) (any, error)

func (load schemaLoader) Load(url string) (any, error) {
	return load(url)
}

type compiledRegexp struct{ *regexp.Regexp }

func (r compiledRegexp) MatchString(s string) bool { return r.Regexp.MatchString(s) }
func (r compiledRegexp) String() string            { return r.Regexp.String() }

// ecmaRegexp rejects Go-only inline flag groups such as (?i) that ECMA-262
// regular expression engines reject.
func ecmaRegexp(pattern string) (jsonschema.Regexp, error) {
	escaped := false
	inClass := false
	for i := 0; i < len(pattern); i++ {
		c := pattern[i]
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' {
			escaped = true
			continue
		}
		if inClass {
			if c == ']' {
				inClass = false
			}
			continue
		}
		if c == '[' {
			inClass = true
			continue
		}
		if c == '(' && i+2 < len(pattern) && pattern[i+1] == '?' {
			next := pattern[i+2]
			if next != ':' && next != '=' && next != '!' && next != '<' {
				return nil, fmt.Errorf("invalid ECMA-262 regular expression group (?%c", next)
			}
		}
	}
	compiled, err := regexp.Compile(pattern)
	if err != nil {
		return nil, err
	}
	return compiledRegexp{compiled}, nil
}
