package httpx

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const errorSchemaRef = "#/components/schemas/Error"

// load decodes the embedded document.
func load(t *testing.T) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(openAPI, &doc); err != nil {
		t.Fatalf("the document is not valid JSON: %v", err)
	}
	return doc
}

// resolve follows a local $ref such as #/components/schemas/Error, and
// returns nil when the pointer leads nowhere.
func resolve(doc map[string]any, ref string) map[string]any {
	rest, ok := strings.CutPrefix(ref, "#/")
	if !ok {
		return nil
	}
	var node any = doc
	for _, key := range strings.Split(rest, "/") {
		obj, ok := node.(map[string]any)
		if !ok {
			return nil
		}
		node = obj[key]
	}
	target, _ := node.(map[string]any)
	return target
}

// refs calls visit for every $ref in node.
func refs(node any, visit func(ref string)) {
	switch n := node.(type) {
	case map[string]any:
		for key, child := range n {
			if s, ok := child.(string); ok && key == "$ref" {
				visit(s)
			}
			refs(child, visit)
		}
	case []any:
		for _, child := range n {
			refs(child, visit)
		}
	}
}

func TestOpenAPIVersion(t *testing.T) {
	if v, _ := load(t)["openapi"].(string); !strings.HasPrefix(v, "3.1") {
		t.Errorf("openapi = %q, want 3.1.x", v)
	}
}

func TestOpenAPIRefsResolve(t *testing.T) {
	doc := load(t)
	refs(doc, func(ref string) {
		if resolve(doc, ref) == nil {
			t.Errorf("$ref %s leads nowhere", ref)
		}
	})
}

func TestOpenAPIOperations(t *testing.T) {
	doc := load(t)
	ids := map[string]string{}
	for path, item := range doc["paths"].(map[string]any) {
		for method, op := range item.(map[string]any) {
			where := strings.ToUpper(method) + " " + path
			operation := op.(map[string]any)

			id, _ := operation["operationId"].(string)
			if id == "" {
				t.Errorf("%s has no operationId", where)
			} else if other, dup := ids[id]; dup {
				t.Errorf("%s and %s share the operationId %s", where, other, id)
			}
			ids[id] = where

			responses, _ := operation["responses"].(map[string]any)
			if len(responses) == 0 {
				t.Errorf("%s has no responses", where)
			}
			for status, response := range responses {
				if strings.HasPrefix(status, "2") {
					continue
				}
				if !answersWithError(doc, response.(map[string]any)) {
					t.Errorf("%s %s does not answer with the Error schema", where, status)
				}
			}
		}
	}
}

// answersWithError reports whether a response, or the component it refers to,
// has the Error schema as its JSON body.
func answersWithError(doc, response map[string]any) bool {
	if ref, ok := response["$ref"].(string); ok {
		response = resolve(doc, ref)
	}
	content, _ := response["content"].(map[string]any)
	media, _ := content["application/json"].(map[string]any)
	schema, _ := media["schema"].(map[string]any)
	return schema["$ref"] == errorSchemaRef
}

func TestDocumented(t *testing.T) {
	routes, err := Documented()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"GET /healthz",
		"GET /openapi.json",
		"DELETE /users/:user_id/rules/:rule_id",
		"GET /users/:user_id/rules/:rule_id/backtest",
		"POST /eval/ticks",
	} {
		found := false
		for _, route := range routes {
			found = found || route == want
		}
		if !found {
			t.Errorf("Documented() lacks %q: %v", want, routes)
		}
	}
}

func TestServeOpenAPI(t *testing.T) {
	r := NewRouter(slog.New(slog.NewTextHandler(io.Discard, nil)))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/openapi.json", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	if !json.Valid(rec.Body.Bytes()) {
		t.Error("the body is not valid JSON")
	}
}
