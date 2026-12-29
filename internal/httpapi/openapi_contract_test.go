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
		// undocumented lists JSON fields deliberately left out of the
		// contract, each with the reason. Add an entry only with a reason a
		// reviewer can check.
		undocumented map[string]string
	}{
		{goType: reflect.TypeOf(domain.Issue{}), pointer: "#/components/schemas/Issue"},
		{goType: reflect.TypeOf(domain.IssueSOPBinding{}), pointer: "#/components/schemas/IssueSOPBinding"},
		{goType: reflect.TypeOf(domain.IssueOperation{}), pointer: "#/components/schemas/IssueOperation"},
		{goType: reflect.TypeOf(domain.IssueFieldChange{}), pointer: "#/components/schemas/IssueFieldChange"},
		{goType: reflect.TypeOf(issueWriteRequest{}), pointer: "#/components/requestBodies/Issue/content/application~1json/schema"},
		{goType: reflect.TypeOf(domain.Project{}), pointer: "#/components/schemas/Project"},
		{goType: reflect.TypeOf(domain.ServiceCredential{}), pointer: "#/components/schemas/ServiceCredential"},
		{goType: reflect.TypeOf(domain.SOPPlaybook{}), pointer: "#/components/schemas/SOPPlaybook"},
		{goType: reflect.TypeOf(domain.RunEvalPolicy{}), pointer: "#/components/schemas/RunEvalPolicy"},
		{goType: reflect.TypeOf(domain.RunEvalDimension{}), pointer: "#/components/schemas/RunEvalDimension"},
		{goType: reflect.TypeOf(domain.SOPDetectionConfig{}), pointer: "#/components/schemas/SOPDetectionConfig"},
		{goType: reflect.TypeOf(domain.EvoBudgetConfig{}), pointer: "#/components/schemas/EvoBudgetConfig"},
		{goType: reflect.TypeOf(domain.RunTiming{}), pointer: "#/components/schemas/RunTiming"},
		{goType: reflect.TypeOf(domain.Run{}), pointer: "#/components/schemas/Run", undocumented: map[string]string{
			"telemetry": "publicRun always clears it; telemetry is delivered by the run stream",
			"logs":      "publicRun always clears it; logs are delivered by runs_logs_list and the run stream",
			// Internal scheduling and workspace bookkeeping; not part of the
			// public contract and being removed from responses.
			"ownerInstanceId":           "internal: engine instance holding the run lease",
			"leaseUntil":                "internal: run lease expiry",
			"executionGeneration":       "internal: lease generation fencing stale workers",
			"workspaceHost":             "internal: host that holds the run workspace",
			"workspaceRoot":             "internal: server filesystem path of the run workspace",
			"workspaceEditorId":         "internal: workspace takeover lock holder",
			"workspaceEditUntil":        "internal: workspace takeover lock expiry",
			"workspaceCleanupNotBefore": "internal: cleanup hold while a preview finalizer needs the workspace",
		}},
	}
	for _, tc := range cases {
		node, ok := contractNode(contract, tc.pointer)
		if !ok {
			t.Errorf("%s: OpenAPI has no %s", tc.goType, tc.pointer)
			continue
		}
		documented := map[string]bool{}
		contractProperties(contract, node, documented, 0)
		fields := map[string]bool{}
		var missing []string
		for _, field := range jsonFieldNames(tc.goType) {
			if !documented[field] && tc.undocumented[field] == "" && !fields[field] {
				missing = append(missing, field)
			}
			fields[field] = true
		}
		if len(missing) > 0 {
			sort.Strings(missing)
			t.Errorf("%s: fields missing from %s in docs/api/openapi.yaml: %s", tc.goType, tc.pointer, strings.Join(missing, ", "))
		}
		for field := range tc.undocumented {
			switch {
			case !fields[field]:
				t.Errorf("%s: exemption %q names no JSON field; remove it", tc.goType, field)
			case documented[field]:
				t.Errorf("%s: %q is exempted but documented in %s; remove the exemption", tc.goType, field, tc.pointer)
			}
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
