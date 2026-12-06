package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// schemaLine is a key of a JSON document: its nesting level, its name, and its data type.
type schemaLine struct {
	depth int
	key   string
	typ   string
}

// jsonSchema returns the keys of a JSON document, nested and with their data type.
// If the content is not valid JSON it returns an error.
func jsonSchema(data []byte) ([]schemaLine, error) {
	var v any
	if err := json.Unmarshal(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")), &v); err != nil {
		return nil, err
	}
	out := []schemaLine{}
	if m, ok := v.(map[string]any); ok {
		emitFields(&out, 0, []map[string]any{m})
	} else {
		emitField(&out, 0, "(root)", []any{v})
	}
	return out, nil
}

// jsonKind returns the data type of a JSON value.
func jsonKind(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case float64:
		return "number"
	case string:
		return "string"
	case map[string]any:
		return "object"
	case []any:
		return "list"
	}
	return "unknown"
}

// emitField writes a key with its type and, if it has children, its nested keys.
// vals are the values that this key takes in the objects at the same level.
func emitField(out *[]schemaLine, depth int, key string, vals []any) {
	var kinds []string
	var inst []map[string]any
	for _, v := range vals {
		k := jsonKind(v)
		if m, ok := v.(map[string]any); ok {
			inst = append(inst, m)
		}
		if list, ok := v.([]any); ok {
			var elems []string
			for _, e := range list {
				addUnique(&elems, jsonKind(e))
				if m, ok := e.(map[string]any); ok {
					inst = append(inst, m)
				}
			}
			if len(elems) > 0 {
				k = "list of " + strings.Join(elems, " | ")
			}
		}
		addUnique(&kinds, k)
	}
	*out = append(*out, schemaLine{depth: depth, key: key, typ: strings.Join(kinds, " | ")})
	if len(inst) > 0 {
		emitFields(out, depth+1, inst)
	}
}

// emitFields writes the keys (merged) of one or more objects at the same level, in alphabetical order.
func emitFields(out *[]schemaLine, depth int, objs []map[string]any) {
	vals := map[string][]any{}
	for _, m := range objs {
		for k, v := range m {
			vals[k] = append(vals[k], v)
		}
	}
	keys := make([]string, 0, len(vals))
	for k := range vals {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		emitField(out, depth, k, vals[k])
	}
}

func addUnique(list *[]string, s string) {
	for _, x := range *list {
		if x == s {
			return
		}
	}
	*list = append(*list, s)
}

// value is the JSON row of the summary: the number of JSON files, their keys, and the invalid ones.
func (s stats) value() string {
	out := fmt.Sprintf("%d files · %d keys", s.jsonFiles, s.jsonKeys)
	if s.jsonInvalid > 0 {
		out += fmt.Sprintf(" · %d invalid", s.jsonInvalid)
	}
	return out
}
