package ai

import (
	"encoding/json/v2"
	"fmt"
	"maps"
	"slices"
)

// toolSchema normalizes typed Go maps and never rewrites the caller's schema.
// A failed strict conversion can have already changed nested properties.
func toolSchema(tool ToolSchema, supported bool) (JSONObject, bool, error) {
	raw, err := json.Marshal(tool.Parameters)
	if err != nil {
		return nil, false, err
	}
	var schema JSONObject
	if err := json.Unmarshal(raw, &schema); err != nil {
		return nil, false, err
	}
	if tool.ConstrainedSampling.Type != "json_schema" {
		return schema, false, nil
	}
	err = strictToolSchema(schema, supported)
	if err == nil {
		return schema, true, nil
	}
	if tool.ConstrainedSampling.Strict == "require" {
		return nil, false, fmt.Errorf("tool %q requires JSON-schema constrained sampling, but %w", tool.Name, err)
	}
	if supported {
		schema = nil
		if err := json.Unmarshal(raw, &schema); err != nil {
			return nil, false, err
		}
	}
	return schema, false, nil
}

func strictToolSchema(schema JSONObject, supported bool) error {
	if !supported {
		return fmt.Errorf("strict tools are unsupported")
	}
	if schema == nil {
		return fmt.Errorf("root schema must have type object")
	}
	if err := strictSchemaNode(schema); err != nil {
		return err
	}
	if schema["type"] != "object" {
		return fmt.Errorf("root schema must have type object")
	}
	return nil
}

func schemaType(schema JSONObject, name string) bool {
	types, _ := schema["type"].([]any)
	return schema["type"] == name || slices.Contains(types, any(name))
}

func schemaAllowsNull(schema JSONObject) bool {
	enum, _ := schema["enum"].([]any)
	value, constant := schema["const"]
	if schemaType(schema, "null") || constant && value == nil || slices.Contains(enum, nil) {
		return true
	}
	variants, _ := schema["anyOf"].([]any)
	for _, v := range variants {
		if child, ok := v.(JSONObject); ok && schemaAllowsNull(child) {
			return true
		}
	}
	return false
}

// Follow Pi's strict JSON Schema subset.
func strictSchemaNode(node any) error {
	s, ok := node.(JSONObject)
	if !ok {
		return fmt.Errorf("boolean schemas are unsupported")
	}
	for _, key := range []string{"$ref", "$defs", "definitions", "allOf", "oneOf", "patternProperties", "dependentSchemas", "dependencies", "unevaluatedProperties", "propertyNames", "contains", "prefixItems", "not", "if", "then", "else"} {
		if _, found := s[key]; found {
			return fmt.Errorf("%s schemas are unsupported", key)
		}
	}
	_, typed := s["type"]
	_, enum := s["enum"]
	union, hasUnion := s["anyOf"]
	if !typed && !enum && !hasUnion {
		return fmt.Errorf("schemas without a type are unsupported")
	}
	if hasUnion {
		variants, _ := union.([]any)
		if len(variants) == 0 {
			return fmt.Errorf("anyOf must contain at least one schema")
		}
		for _, variant := range variants {
			child, _ := variant.(JSONObject)
			_, props := child["properties"]
			_, items := child["items"]
			if props || items || schemaType(child, "object") || schemaType(child, "array") {
				return fmt.Errorf("object and array unions are unsupported")
			}
			if err := strictSchemaNode(variant); err != nil {
				return err
			}
		}
	}
	if items, exists := s["items"]; exists {
		if _, tuple := items.([]any); tuple {
			return fmt.Errorf("tuple schemas are unsupported")
		}
		if err := strictSchemaNode(items); err != nil {
			return err
		}
	}
	properties, exists := s["properties"]
	if s["type"] != "object" {
		if exists {
			return fmt.Errorf("properties require type object")
		}
		return nil
	}
	if extra, present := s["additionalProperties"]; present && extra != false {
		return fmt.Errorf("schema-valued or true additionalProperties is unsupported")
	}
	props, ok := properties.(JSONObject)
	if exists && !ok {
		return fmt.Errorf("object properties must be a schema map")
	}
	required := map[string]bool{}
	if raw, present := s["required"]; present {
		keys, ok := raw.([]any)
		if !ok {
			return fmt.Errorf("object required must be a string array")
		}
		for _, v := range keys {
			key, ok := v.(string)
			if !ok {
				return fmt.Errorf("object required must be a string array")
			}
			if _, found := props[key]; !found {
				return fmt.Errorf("required contains an unknown property")
			}
			required[key] = true
		}
	}
	names := slices.Sorted(maps.Keys(props))
	for _, key := range names {
		child := props[key]
		if err := strictSchemaNode(child); err != nil {
			return err
		}
		if obj, ok := child.(JSONObject); ok && !required[key] && !schemaAllowsNull(obj) {
			props[key] = JSONObject{"anyOf": []any{child, JSONObject{"type": "null"}}}
		}
	}
	s["required"], s["additionalProperties"] = names, false
	return nil
}
