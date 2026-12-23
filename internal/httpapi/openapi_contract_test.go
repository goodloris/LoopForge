package httpapi

import (
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"

	apidocs "agentflow/docs/api"
	"agentflow/internal/domain"
)

// TestOpenAPIDocumentsGoFields fails when a Go type that a public endpoint
// reads or returns has a JSON field its OpenAPI schema does not list. MCP tool
// schemas are built from the contract, so an undocumented field is invisible
// to agents that call the platform over MCP.
func TestOpenAPIDocumentsGoFields(t *testing.T) {
	var contract map[string]any
	if err := yaml.Unmarshal(apidocs.OpenAPI, &contract); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		goType  reflect.Type
		pointer string
	}{
		{reflect.TypeOf(domain.Issue{}), "#/components/schemas/Issue"},
		{reflect.TypeOf(domain.IssueSOPBinding{}), "#/components/schemas/IssueSOPBinding"},
		{reflect.TypeOf(domain.IssueOperation{}), "#/components/schemas/IssueOperation"},
		{reflect.TypeOf(domain.IssueFieldChange{}), "#/components/schemas/IssueFieldChange"},
		{reflect.TypeOf(issueWriteRequest{}), "#/components/requestBodies/Issue/content/application~1json/schema"},
	}
	for _, tc := range cases {
		node, ok := contractNode(contract, tc.pointer)
		if !ok {
			t.Errorf("%s: OpenAPI has no %s", tc.goType, tc.pointer)
			continue
		}
		documented := map[string]bool{}
		contractProperties(contract, node, documented, 0)
		var missing []string
		seen := map[string]bool{}
		for _, field := range jsonFieldNames(tc.goType) {
			if !documented[field] && !seen[field] {
				missing = append(missing, field)
			}
			seen[field] = true
		}
		if len(missing) > 0 {
			sort.Strings(missing)
			t.Errorf("%s: fields missing from %s in docs/api/openapi.yaml: %s", tc.goType, tc.pointer, strings.Join(missing, ", "))
		}
	}
}

// contractNode resolves a local JSON pointer such as #/components/schemas/Issue.
func contractNode(contract map[string]any, pointer string) (map[string]any, bool) {
	var node any = contract
	for _, part := range strings.Split(strings.TrimPrefix(pointer, "#/"), "/") {
		part = strings.ReplaceAll(strings.ReplaceAll(part, "~1", "/"), "~0", "~")
		object, ok := node.(map[string]any)
		if !ok {
			return nil, false
		}
		node = object[part]
	}
	object, ok := node.(map[string]any)
	return object, ok
}

// contractProperties collects property names of a schema, following $ref and allOf.
func contractProperties(contract, schema map[string]any, out map[string]bool, depth int) {
	if depth > 16 {
		return
	}
	if ref, ok := schema["$ref"].(string); ok {
		if target, found := contractNode(contract, ref); found {
			contractProperties(contract, target, out, depth+1)
		}
	}
	if parts, ok := schema["allOf"].([]any); ok {
		for _, part := range parts {
			if object, ok := part.(map[string]any); ok {
				contractProperties(contract, object, out, depth+1)
			}
		}
	}
	if properties, ok := schema["properties"].(map[string]any); ok {
		for name := range properties {
			out[name] = true
		}
	}
}

// jsonFieldNames lists the JSON keys encoding/json uses for t, flattening
// embedded structs without a JSON name.
func jsonFieldNames(t reflect.Type) []string {
	var names []string
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		name := strings.Split(field.Tag.Get("json"), ",")[0]
		if name == "-" {
			continue
		}
		if field.Anonymous && name == "" {
			embedded := field.Type
			if embedded.Kind() == reflect.Pointer {
				embedded = embedded.Elem()
			}
			if embedded.Kind() == reflect.Struct {
				names = append(names, jsonFieldNames(embedded)...)
				continue
			}
		}
		if !field.IsExported() {
			continue
		}
		if name == "" {
			name = field.Name
		}
		names = append(names, name)
	}
	return names
}
