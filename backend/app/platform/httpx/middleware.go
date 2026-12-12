package httpx

import (
	"crypto/rand"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"runtime/debug"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
)

// requestIDKey is where requestID keeps the id in the gin context.
const requestIDKey = "request_id"

// requestID gives every request a random id. It is returned in the
// X-Request-Id header and written on the request's log lines.
func requestID() gin.HandlerFunc {
	return func(c *gin.Context) {
		id := rand.Text()
		c.Set(requestIDKey, id)
		c.Header("X-Request-Id", id)
		c.Next()
	}
}

// accessLog writes one line per request, at error level for a 5xx answer.
func accessLog(logger *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()

		level := slog.LevelInfo
		if c.Writer.Status() >= http.StatusInternalServerError {
			level = slog.LevelError
		}
		attrs := make([]slog.Attr, 0, 8)
		if len(c.Errors) > 0 {
			attrs = append(attrs, slog.String("error", c.Errors.String())) // what InternalError recorded
		}
		logger.LogAttrs(c.Request.Context(), level, "http request", append(attrs,
			slog.String("request_id", c.GetString(requestIDKey)),
			slog.String("method", c.Request.Method),
			slog.String("path", c.Request.URL.Path),
			slog.Int("status", c.Writer.Status()),
			slog.Int("bytes", max(c.Writer.Size(), 0)),
			slog.Float64("duration_ms", float64(time.Since(start))/float64(time.Millisecond)),
			slog.String("client_ip", c.ClientIP()),
		)...)
	}
}

// pathParams decodes every path parameter as a path segment, where "+" is a
// plus sign (gin's own decoding reads it as a space, which is right only in a
// query string). It refuses a value the database cannot store as text.
func pathParams() gin.HandlerFunc {
	return func(c *gin.Context) {
		for i, p := range c.Params {
			value, err := url.PathUnescape(p.Value)
			if err != nil || !utf8.ValidString(value) || strings.ContainsRune(value, 0) {
				Error(c, http.StatusBadRequest, "the "+p.Key+" in the path is not valid UTF-8 text")
				return
			}
			c.Params[i].Value = value
		}
		c.Next()
	}
}

// recovery turns a panic in a handler into a logged 500 with the JSON error
// shape, instead of a dropped connection.
func recovery(logger *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			r := recover()
			if r == nil {
				return
			}
			logger.ErrorContext(c.Request.Context(), "panic in handler",
				"request_id", c.GetString(requestIDKey),
				"panic", fmt.Sprint(r),
				"stack", string(debug.Stack()),
			)
			if c.Writer.Written() {
				c.Abort() // the status line is already on the wire
				return
			}
			Error(c, http.StatusInternalServerError, "internal error")
		}()
		c.Next()
	}
}
