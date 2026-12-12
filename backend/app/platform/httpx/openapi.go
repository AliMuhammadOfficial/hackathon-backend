package httpx

import (
	_ "embed" // the OpenAPI document
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
)

// openAPI is the hand-written description of every route, for AI agents and
// people who write rules without reading the code. A task that adds a route
// adds it here in the same change.
//
//go:embed openapi.json
var openAPI []byte

// serveOpenAPI answers with the document itself.
func serveOpenAPI(c *gin.Context) {
	c.Data(http.StatusOK, "application/json; charset=utf-8", openAPI)
}

// pathParam matches a {name} segment of an OpenAPI path.
var pathParam = regexp.MustCompile(`\{([^}/]+)\}`)

// Documented returns the routes the document describes as "METHOD /path",
// sorted, with each {param} written the way gin does, :param. A test compares
// it with the routes the router has, so that a route cannot be left out of the
// document, nor documented without existing.
func Documented() ([]string, error) {
	var doc struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(openAPI, &doc); err != nil {
		return nil, fmt.Errorf("openapi.json: %w", err)
	}
	var routes []string
	for path, operations := range doc.Paths {
		ginPath := pathParam.ReplaceAllString(path, ":$1")
		for method := range operations {
			routes = append(routes, strings.ToUpper(method)+" "+ginPath)
		}
	}
	slices.Sort(routes)
	return routes, nil
}
