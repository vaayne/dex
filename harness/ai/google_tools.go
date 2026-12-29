package ai

import "strings"

func googleTools(payload JSONObject, tools []ToolSchema, m *Model, choice string) error {
	supported := m.googleModernGemini()
	if override := m.Capabilities.Google.SupportsStrictMode; override != nil {
		supported = *override
	}
	var declarations []JSONObject
	validated := false
	for _, tool := range tools {
		schema, strict, err := toolSchema(tool, supported)
		if err != nil {
			return err
		}
		validated = validated || strict
		googleSchema(schema, false)
		declarations = append(declarations, JSONObject{"name": tool.Name, "description": tool.Description, "parametersJsonSchema": schema})
	}
	payload["tools"] = []JSONObject{{"functionDeclarations": declarations}}
	mode := ""
	switch {
	case choice == "none" || choice == "any":
		mode = strings.ToUpper(choice)
	case validated:
		mode = "VALIDATED"
	case choice != "":
		mode = "AUTO"
	}
	if mode != "" {
		payload["toolConfig"] = JSONObject{"functionCallingConfig": JSONObject{"mode": mode}}
	}
	return nil
}

// Google accepts single-value enums in place of string and number const
// constraints. Leave property names and literal objects in examples intact.
func googleSchema(node any, names bool) {
	switch v := node.(type) {
	case []any:
		for _, child := range v {
			googleSchema(child, false)
		}
	case JSONObject:
		for k, child := range v {
			if names {
				googleSchema(child, false)
				continue
			}
			switch k {
			case "properties", "patternProperties", "$defs", "definitions", "dependentSchemas", "dependencies":
				googleSchema(child, true)
			case "items", "prefixItems", "allOf", "anyOf", "oneOf", "not", "if", "then", "else", "additionalProperties", "unevaluatedProperties", "propertyNames", "additionalItems", "unevaluatedItems", "contains", "contentSchema":
				googleSchema(child, false)
			}
		}
		if _, ok := v["enum"]; !names && !ok {
			switch value := v["const"].(type) {
			case string, float64:
				delete(v, "const")
				v["enum"] = []any{value}
			}
		}
	}
}
