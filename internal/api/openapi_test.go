package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"testing"
)

type openAPIDoc struct {
	Info struct {
		Version string `json:"version"`
	} `json:"info"`
	Paths map[string]map[string]json.RawMessage `json:"paths"`
}

func loadOpenAPI(t *testing.T, path string) openAPIDoc {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc openAPIDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("%s is not valid JSON: %v", path, err)
	}
	return doc
}

func openAPIKey(method, path string) string {
	return method + " " + path
}

// documented routes are the operations in the document, in a stable order.
func documentedRoutes(doc openAPIDoc) []string {
	var keys []string
	for path, item := range doc.Paths {
		for method := range item {
			switch method {
			case "get", "post", "put", "delete", "patch":
				keys = append(keys, openAPIKey(strings.ToUpper(method), path))
			}
		}
	}
	sort.Strings(keys)
	return keys
}

// liveRoutes converts Echo's `:param` and `*` syntax to OpenAPI templates.
func liveRoutes(t *testing.T) []string {
	t.Helper()
	e := New(nil, Config{})
	var keys []string
	for _, route := range e.Router().Routes() {
		// The explorer, the wallet, the workspace, their assets, and the root
		// redirect are HTML pages, not JSON API routes.
		if route.Path == "/" || strings.HasPrefix(route.Path, "/explorer") ||
			strings.HasPrefix(route.Path, "/wallet") || strings.HasPrefix(route.Path, "/workspace") {
			continue
		}
		path := route.Path
		segments := strings.Split(path, "/")
		for i, segment := range segments {
			if strings.HasPrefix(segment, ":") {
				segments[i] = "{" + strings.TrimPrefix(segment, ":") + "}"
			}
			if strings.HasPrefix(segment, "*") {
				segments[i] = "{path}"
			}
		}
		keys = append(keys, openAPIKey(route.Method, strings.Join(segments, "/")))
	}
	sort.Strings(keys)
	return keys
}

func TestOpenAPIDescribesEveryRoute(t *testing.T) {
	doc := loadOpenAPI(t, "openapi.json")
	if doc.Info.Version != "1.0.0" {
		t.Fatalf("info.version = %q", doc.Info.Version)
	}
	documented := documentedRoutes(doc)
	live := liveRoutes(t)
	if strings.Join(documented, "\n") != strings.Join(live, "\n") {
		t.Fatalf("documented routes do not match live routes\nlive:\n%s\n\ndocumented:\n%s",
			strings.Join(live, "\n"), strings.Join(documented, "\n"))
	}
}

func TestEveryOperationHasResponsesAndErrorSchema(t *testing.T) {
	doc := loadOpenAPI(t, "openapi.json")
	for path, item := range doc.Paths {
		for method, raw := range item {
			switch method {
			case "get", "post", "put", "delete", "patch":
			default:
				continue
			}
			var operation struct {
				Responses map[string]struct {
					Content map[string]struct {
						Schema struct {
							Ref string `json:"$ref"`
						} `json:"schema"`
					} `json:"content"`
				} `json:"responses"`
			}
			if err := json.Unmarshal(raw, &operation); err != nil {
				t.Fatalf("%s %s: %v", method, path, err)
			}
			if len(operation.Responses) == 0 {
				t.Fatalf("%s %s has no responses", method, path)
			}
			var found bool
			for _, response := range operation.Responses {
				for _, content := range response.Content {
					if content.Schema.Ref == "#/components/schemas/Error" {
						found = true
					}
				}
			}
			if !found {
				t.Fatalf("%s %s does not reference the Error schema", method, path)
			}
		}
	}
}

func TestDeprecatedOperationCarriesTheSunset(t *testing.T) {
	doc := loadOpenAPI(t, "openapi.json")
	var operation struct {
		Deprecated  bool   `json:"deprecated"`
		Description string `json:"description"`
	}
	item := doc.Paths["/v1/transactions/{hash}/status"]
	if err := json.Unmarshal(item["get"], &operation); err != nil {
		t.Fatal(err)
	}
	if !operation.Deprecated || !strings.Contains(operation.Description, "Sunset") {
		t.Fatalf("deprecated alias = %+v", operation)
	}
}

func TestServedDocumentMatchesSpec(t *testing.T) {
	embedded, err := os.ReadFile("openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	shared, err := os.ReadFile("../../spec/openapi/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	if string(embedded) != string(shared) {
		t.Fatal("internal/api/openapi.json and spec/openapi/openapi.json differ")
	}

	n, _ := newTestNode(t, 0)
	request := httptest.NewRequest(http.MethodGet, "/v1/openapi.json", nil)
	recorder := httptest.NewRecorder()
	New(n, Config{}).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d", recorder.Code)
	}
	if got := recorder.Header().Get("Content-Type"); !strings.HasPrefix(got, "application/json") {
		t.Fatalf("Content-Type = %q", got)
	}
	if recorder.Body.String() != string(shared) {
		t.Fatal("served document differs from spec/openapi/openapi.json")
	}
}

func TestProtectedOperationsDeclareSecurity(t *testing.T) {
	raw, err := os.ReadFile("openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		Paths      map[string]map[string]json.RawMessage `json:"paths"`
		Components struct {
			SecuritySchemes map[string]json.RawMessage `json:"securitySchemes"`
		} `json:"components"`
	}
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"bearerAuth", "mtls"} {
		if _, ok := document.Components.SecuritySchemes[name]; !ok {
			t.Fatalf("security scheme %q is missing", name)
		}
	}
	securityOf := func(path, method string) []map[string][]string {
		var operation struct {
			Security []map[string][]string `json:"security"`
		}
		if err := json.Unmarshal(document.Paths[path][method], &operation); err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		return operation.Security
	}
	for path, method := range map[string]string{
		"/v1/transactions": "post", "/v1/faucet": "post", "/v1/workspace": "get",
	} {
		if len(securityOf(path, method)) == 0 {
			t.Fatalf("%s %s has no security requirement", method, path)
		}
	}
	produce := securityOf("/v1/blocks/produce", "post")
	if len(produce) != 2 || produce[0]["bearerAuth"] == nil || produce[1]["mtls"] == nil {
		t.Fatalf("produce security = %+v", produce)
	}
	if len(securityOf("/v1/blocks", "get")) != 0 {
		t.Fatal("public reads must not require a credential")
	}
}

// TestEveryOperationHasAnOperationID: operation IDs name the gRPC methods
// generated from this document, so each must exist and be unique.
func TestEveryOperationHasAnOperationID(t *testing.T) {
	raw, err := os.ReadFile("openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Paths map[string]map[string]struct {
			OperationID string `json:"operationId"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{}
	for path, ops := range doc.Paths {
		for method, op := range ops {
			where := strings.ToUpper(method) + " " + path
			if op.OperationID == "" {
				t.Errorf("%s has no operationId", where)
				continue
			}
			if other, dup := seen[op.OperationID]; dup {
				t.Errorf("%s and %s share operationId %s", where, other, op.OperationID)
			}
			seen[op.OperationID] = where
		}
	}
}
