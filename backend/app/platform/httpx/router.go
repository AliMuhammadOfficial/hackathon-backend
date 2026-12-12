package httpx

import (
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"
)

// NewRouter returns a gin engine with the middleware chain and the routes that
// belong to no domain. Each domain's controller registers its own routes on
// the result.
func NewRouter(logger *slog.Logger) *gin.Engine {
	gin.SetMode(gin.ReleaseMode) // debug mode prints lines that are not JSON

	r := gin.New()
	// Route on the escaped path, so an encoded "/" in a user id stays inside
	// its segment, and leave the decoding of the parameters to pathParams.
	r.UseEscapedPath = true
	r.UnescapePathValues = false
	r.HandleMethodNotAllowed = true
	r.RedirectTrailingSlash = false // a redirect would skip the chain below and answer in HTML

	// Outermost first. The access log wraps recovery so that a panic is
	// logged as the 500 it became.
	r.Use(requestID(), accessLog(logger), recovery(logger), pathParams())

	r.NoRoute(func(c *gin.Context) {
		Error(c, http.StatusNotFound, "no route for "+c.Request.Method+" "+c.Request.URL.Path)
	})
	r.NoMethod(func(c *gin.Context) {
		Error(c, http.StatusMethodNotAllowed, "method "+c.Request.Method+" is not allowed for "+c.Request.URL.Path)
	})
	r.GET("/healthz", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})
	r.GET("/openapi.json", serveOpenAPI)
	return r
}
