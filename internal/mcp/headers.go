package mcp

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

type parameterHeader struct {
	name string
	path []string
	kind string
}

// schemaParameterHeaders checks that annotations are reachable through properties
// and each names a distinct HTTP header for a primitive value.
func schemaParameterHeaders(schema map[string]any) ([]parameterHeader, error) {
	var headers []parameterHeader
	used := make(map[string]bool)
	var visit func(node any, path []string, reachable bool) error
	visit = func(node any, path []string, reachable bool) error {
		switch node := node.(type) {
		case map[string]any:
			if annotation, exists := node["x-mcp-header"]; exists {
				name, _ := annotation.(string)
				kind, _ := node["type"].(string)
				field := http.CanonicalHeaderKey("Mcp-Param-" + name)
				if !reachable || len(path) == 0 || !validHeaderToken(name) || used[field] || (kind != "integer" && kind != "string" && kind != "boolean") {
					return fmt.Errorf("%w: invalid x-mcp-header annotation", ErrProtocol)
				}
				headers = append(headers, parameterHeader{name: field, path: path, kind: kind})
				used[field] = true
			}
			for key, child := range node {
				if properties, ok := child.(map[string]any); key == "properties" && ok {
					for name, property := range properties {
						if err := visit(property, slices.Concat(path, []string{name}), reachable); err != nil {
							return err
						}
					}
				} else if err := visit(child, nil, false); err != nil {
					return err
				}
			}
		case []any:
			for _, child := range node {
				if err := visit(child, nil, false); err != nil {
					return err
				}
			}
		}
		return nil
	}
	err := visit(schema, nil, true)
	return headers, err
}

func validHeaderToken(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if !('a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || strings.ContainsRune("!#$%&'*+-.^_`|~", c)) {
			return false
		}
	}
	return true
}

func mirrorParameterHeaders(definitions []parameterHeader, args map[string]any) (http.Header, error) {
	headers := make(http.Header, len(definitions))
	for _, def := range definitions {
		var value any = args
		var exists bool
		for _, key := range def.path {
			object, _ := value.(map[string]any)
			value, exists = object[key]
		}
		if !exists {
			continue
		}
		var wire string
		var valid bool
		switch v := value.(type) {
		case string:
			wire, valid = v, def.kind == "string"
		case bool:
			wire, valid = strconv.FormatBool(v), def.kind == "boolean"
		case json.Number:
			integer, err := v.Int64()
			wire = strconv.FormatInt(integer, 10)
			valid = def.kind == "integer" && err == nil && integer >= -(1<<53)+1 && integer <= (1<<53)-1
		}
		if !valid {
			return nil, fmt.Errorf("%w: invalid argument for %s", ErrInvalidConfig, def.name)
		}
		headers.Set(def.name, encodeHeaderValue(wire))
	}
	return headers, nil
}

func encodeHeaderValue(value string) string {
	safe := strings.TrimSpace(value) == value && !(strings.HasPrefix(value, "=?base64?") && strings.HasSuffix(value, "?="))
	for _, c := range value {
		safe = safe && (c == '\t' || c >= ' ' && c <= '~')
	}
	if safe {
		return value
	}
	return "=?base64?" + base64.StdEncoding.EncodeToString([]byte(value)) + "?="
}
