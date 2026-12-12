// Package httpx is the HTTP plumbing every domain shares: the router with its
// middleware chain, the error shape, request body decoding and the server
// lifecycle.
package httpx

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
)

// DefaultBodyLimit is the largest request body, in bytes, that an endpoint
// accepts unless it has a reason to take more.
const DefaultBodyLimit = 1 << 20

// Error answers the request with status and the body {"error": message}, the
// shape of every non-2xx response, and stops the handler chain.
func Error(c *gin.Context, status int, message string) {
	c.AbortWithStatusJSON(status, gin.H{"error": message})
}

// InternalError answers 500 for a failure that is not the client's doing. The
// client gets no internals; err goes to the request's access log line.
func InternalError(c *gin.Context, err error) {
	_ = c.Error(err) // gin returns the error it was given
	Error(c, http.StatusInternalServerError, "internal error")
}

// DecodeJSON reads a request body of at most limit bytes into dst. When it
// cannot, it answers the request itself and returns false.
//
// The limit is applied here, where the body is read, and not by a middleware:
// each endpoint states its own, and one that reads no body needs none.
func DecodeJSON(c *gin.Context, limit int64, dst any) bool {
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, limit))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			Error(c, http.StatusRequestEntityTooLarge, fmt.Sprintf("request body is larger than %d bytes", limit))
			return false
		}
		Error(c, http.StatusBadRequest, "request body could not be read")
		return false
	}
	// encoding/json would quietly replace the bad bytes; the database would not.
	if !utf8.Valid(body) {
		Error(c, http.StatusBadRequest, "request body is not valid UTF-8")
		return false
	}
	if err := json.Unmarshal(body, dst); err != nil {
		Error(c, http.StatusBadRequest, "request body is not valid JSON: "+err.Error())
		return false
	}
	return true
}

// TimeLayout is how every instant in a response is written: RFC 3339 in UTC
// with exactly three fractional digits. Format a time in UTC with it.
const TimeLayout = "2006-01-02T15:04:05.000Z"
