package cmd

import (
	"io"
	"log/slog"
	"slices"
	"testing"

	"alertengine/app/platform/httpx"
)

// TestEveryRouteIsDocumented keeps the router and the OpenAPI document in
// step: a route missing from the document, or documented without existing,
// fails here.
func TestEveryRouteIsDocumented(t *testing.T) {
	documented, err := httpx.Documented()
	if err != nil {
		t.Fatal(err)
	}
	var served []string
	for _, r := range (api{}).router(slog.New(slog.NewTextHandler(io.Discard, nil))).Routes() {
		served = append(served, r.Method+" "+r.Path)
	}
	slices.Sort(served)
	if !slices.Equal(served, documented) {
		t.Errorf("routes served and documented differ\nserved:     %v\ndocumented: %v", served, documented)
	}
}
