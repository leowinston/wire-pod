package lab

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"unicode/utf8"
)

// schema is the part of JSON Schema that actions may use. A keyword outside it
// is an error, so that nobody relies on a limit that isn't checked.
type schema struct {
	Type                 string            `json:"type"`
	Description          string            `json:"description,omitempty"`
	Properties           map[string]schema `json:"properties,omitempty"`
	Required             []string          `json:"required,omitempty"`
	AdditionalProperties *bool             `json:"additionalProperties,omitempty"`
	Enum                 []any             `json:"enum,omitempty"`
	Minimum              *float64          `json:"minimum,omitempty"`
	Maximum              *float64          `json:"maximum,omitempty"`
	MaxLength            *int              `json:"maxLength,omitempty"`
	Pattern              string            `json:"pattern,omitempty"`
	Items                *schema           `json:"items,omitempty"`
	MinItems             *int              `json:"minItems,omitempty"`
	MaxItems             *int              `json:"maxItems,omitempty"`
}

func parseSchema(raw json.RawMessage) (schema, error) {
	var s schema
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return s, fmt.Errorf("parameter schema: %w", err)
	}
	if s.Type != "object" {
		return s, fmt.Errorf(`parameter schema: the top level must have type "object"`)
	}
	return s, s.check("")
}

func (s schema) check(path string) error {
	switch s.Type {
	case "object", "array", "string", "number", "integer", "boolean":
	default:
		return fmt.Errorf("parameter schema: %s has unknown type %q", at(path), s.Type)
	}
	if _, err := regexp.Compile(s.Pattern); err != nil {
		return fmt.Errorf("parameter schema: %s: %w", at(path), err)
	}
	for name, p := range s.Properties {
		if err := p.check(join(path, name)); err != nil {
			return err
		}
	}
	for _, r := range s.Required {
		if _, ok := s.Properties[r]; !ok {
			return fmt.Errorf("parameter schema: %s is required but not described", at(join(path, r)))
		}
	}
	if s.Items != nil {
		return s.Items.check(path + "[]")
	}
	return nil
}

// validate checks v, which came from encoding/json. Unlike JSON Schema, a
// property that isn't described is refused unless additionalProperties is true:
// a misspelled argument should be heard about.
func (s schema) validate(v any, path string) error {
	if len(s.Enum) > 0 {
		ok := false
		for _, e := range s.Enum {
			ok = ok || same(e, v)
		}
		if !ok {
			list, _ := json.Marshal(s.Enum)
			return fmt.Errorf("%s must be one of %s", at(path), list)
		}
	}
	switch s.Type {
	case "object":
		m, ok := v.(map[string]any)
		if !ok {
			return fmt.Errorf("%s must be an object", at(path))
		}
		for _, r := range s.Required {
			if _, ok := m[r]; !ok {
				return fmt.Errorf("%s is missing", at(join(path, r)))
			}
		}
		names := make([]string, 0, len(m))
		for name := range m {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			p, ok := s.Properties[name]
			if !ok {
				if s.AdditionalProperties != nil && *s.AdditionalProperties {
					continue
				}
				return fmt.Errorf("%s is not a known argument", at(join(path, name)))
			}
			if err := p.validate(m[name], join(path, name)); err != nil {
				return err
			}
		}
	case "array":
		a, ok := v.([]any)
		if !ok {
			return fmt.Errorf("%s must be a list", at(path))
		}
		if s.MinItems != nil && len(a) < *s.MinItems {
			return fmt.Errorf("%s needs at least %d items", at(path), *s.MinItems)
		}
		if s.MaxItems != nil && len(a) > *s.MaxItems {
			return fmt.Errorf("%s takes at most %d items", at(path), *s.MaxItems)
		}
		if s.Items != nil {
			for i, item := range a {
				if err := s.Items.validate(item, fmt.Sprintf("%s[%d]", path, i)); err != nil {
					return err
				}
			}
		}
	case "string":
		str, ok := v.(string)
		if !ok {
			return fmt.Errorf("%s must be text", at(path))
		}
		if s.MaxLength != nil && utf8.RuneCountInString(str) > *s.MaxLength {
			return fmt.Errorf("%s is longer than %d characters", at(path), *s.MaxLength)
		}
		if s.Pattern != "" && !regexp.MustCompile(s.Pattern).MatchString(str) {
			return fmt.Errorf("%s doesn't look like %s", at(path), s.Pattern)
		}
	case "number", "integer":
		n, ok := v.(float64)
		if !ok {
			return fmt.Errorf("%s must be a number", at(path))
		}
		if s.Type == "integer" && n != math.Trunc(n) {
			return fmt.Errorf("%s must be a whole number", at(path))
		}
		if s.Minimum != nil && n < *s.Minimum {
			return fmt.Errorf("%s must be at least %v", at(path), *s.Minimum)
		}
		if s.Maximum != nil && n > *s.Maximum {
			return fmt.Errorf("%s must be at most %v", at(path), *s.Maximum)
		}
	case "boolean":
		if _, ok := v.(bool); !ok {
			return fmt.Errorf("%s must be true or false", at(path))
		}
	}
	return nil
}

func at(path string) string {
	if path == "" {
		return "the arguments"
	}
	return path
}

func join(path, name string) string {
	if path == "" {
		return name
	}
	return path + "." + name
}

// same compares two JSON-like values, whatever Go number type they hold.
func same(a, b any) bool {
	if x, ok := number(a); ok {
		y, ok := number(b)
		return ok && x == y
	}
	switch a := a.(type) {
	case string:
		b, ok := b.(string)
		return ok && a == b
	case bool:
		b, ok := b.(bool)
		return ok && a == b
	case nil:
		return b == nil
	}
	x, errX := json.Marshal(a)
	y, errY := json.Marshal(b)
	return errX == nil && errY == nil && bytes.Equal(x, y)
}

func number(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case uint32:
		return float64(n), true
	case uint64:
		return float64(n), true
	}
	return 0, false
}
