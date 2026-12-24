package agents

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strings"
)

// ExtractJSON extracts a JSON object from raw LLM text, stripping optional markdown code fences.
func ExtractJSON(raw string) ([]byte, error) {
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmed, "```") {
		lines := strings.Split(trimmed, "\n")
		if len(lines) >= 2 {
			lines = lines[1:]
		}
		if len(lines) > 0 && strings.HasPrefix(strings.TrimSpace(lines[len(lines)-1]), "```") {
			lines = lines[:len(lines)-1]
		}
		trimmed = strings.TrimSpace(strings.Join(lines, "\n"))
	}
	start := strings.IndexByte(trimmed, '{')
	end := strings.LastIndexByte(trimmed, '}')
	if start == -1 || end == -1 || end < start {
		return nil, fmt.Errorf("no JSON object found in output")
	}
	candidate := []byte(trimmed[start : end+1])
	if !json.Valid(candidate) {
		return nil, fmt.Errorf("extracted content is not valid JSON")
	}
	return candidate, nil
}

// ValidateAgainstSchema validates rawJSON against a JSON Schema file on disk.
func ValidateAgainstSchema(schemaPath string, rawJSON []byte) error {
	schemaBytes, err := os.ReadFile(schemaPath)
	if err != nil {
		return fmt.Errorf("read schema %s: %w", schemaPath, err)
	}
	var schema map[string]any
	if err := json.Unmarshal(schemaBytes, &schema); err != nil {
		return fmt.Errorf("parse schema %s: %w", schemaPath, err)
	}
	dec := json.NewDecoder(bytes.NewReader(rawJSON))
	dec.UseNumber()
	var doc any
	if err := dec.Decode(&doc); err != nil {
		return fmt.Errorf("parse json payload: %w", err)
	}
	return validateNode("$", schema, doc)
}

func validateNode(path string, schema map[string]any, val any) error {
	if expectedType, ok := schema["type"].(string); ok {
		if err := checkType(path, expectedType, val); err != nil {
			return err
		}
	}

	if enumVals, ok := schema["enum"].([]any); ok {
		matched := false
		for _, e := range enumVals {
			if fmt.Sprintf("%v", e) == fmt.Sprintf("%v", val) {
				matched = true
				break
			}
		}
		if !matched {
			return fmt.Errorf("%s: value %v not in enum %v", path, val, enumVals)
		}
	}

	switch v := val.(type) {
	case string:
		if minLen, ok := toInt(schema["minLength"]); ok && len(v) < minLen {
			return fmt.Errorf("%s: string length %d < minLength %d", path, len(v), minLen)
		}
	case json.Number:
		f, err := v.Float64()
		if err != nil {
			return fmt.Errorf("%s: invalid number: %w", path, err)
		}
		if minVal, ok := toFloat(schema["minimum"]); ok && f < minVal {
			return fmt.Errorf("%s: value %v < minimum %v", path, f, minVal)
		}
	case []any:
		if minItems, ok := toInt(schema["minItems"]); ok && len(v) < minItems {
			return fmt.Errorf("%s: array length %d < minItems %d", path, len(v), minItems)
		}
		if itemSchema, ok := schema["items"].(map[string]any); ok {
			for i, item := range v {
				if err := validateNode(fmt.Sprintf("%s[%d]", path, i), itemSchema, item); err != nil {
					return err
				}
			}
		}
	case map[string]any:
		if reqRaw, ok := schema["required"].([]any); ok {
			for _, r := range reqRaw {
				reqKey, _ := r.(string)
				if _, exists := v[reqKey]; !exists {
					return fmt.Errorf("%s: missing required property %q", path, reqKey)
				}
			}
		}
		props, _ := schema["properties"].(map[string]any)
		addProps, hasAddProps := schema["additionalProperties"].(bool)
		for k, propVal := range v {
			propSchema, defined := props[k].(map[string]any)
			if !defined {
				if hasAddProps && !addProps {
					return fmt.Errorf("%s: additional property %q is not allowed", path, k)
				}
				continue
			}
			if err := validateNode(path+"."+k, propSchema, propVal); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkType(path, expected string, val any) error {
	switch expected {
	case "object":
		if _, ok := val.(map[string]any); !ok {
			return fmt.Errorf("%s: expected object, got %T", path, val)
		}
	case "array":
		if _, ok := val.([]any); !ok {
			return fmt.Errorf("%s: expected array, got %T", path, val)
		}
	case "string":
		if _, ok := val.(string); !ok {
			return fmt.Errorf("%s: expected string, got %T", path, val)
		}
	case "boolean":
		if _, ok := val.(bool); !ok {
			return fmt.Errorf("%s: expected boolean, got %T", path, val)
		}
	case "integer":
		num, ok := val.(json.Number)
		if !ok {
			return fmt.Errorf("%s: expected integer, got %T", path, val)
		}
		f, err := num.Float64()
		if err != nil || math.Trunc(f) != f {
			return fmt.Errorf("%s: expected integer, got %v", path, num)
		}
	case "number":
		if _, ok := val.(json.Number); !ok {
			return fmt.Errorf("%s: expected number, got %T", path, val)
		}
	}
	return nil
}

func toInt(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		return int(n), true
	case int:
		return n, true
	case json.Number:
		i, err := n.Int64()
		return int(i), err == nil
	}
	return 0, false
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	}
	return 0, false
}
