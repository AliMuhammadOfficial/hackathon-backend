package httpx

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestRouter(t *testing.T) {
	var logs bytes.Buffer
	r := NewRouter(slog.New(slog.NewJSONHandler(&logs, nil)))
	r.POST("/echo", func(c *gin.Context) {
		var body map[string]any
		if !DecodeJSON(c, 64, &body) {
			return
		}
		c.JSON(http.StatusOK, body)
	})
	r.GET("/panic", func(*gin.Context) { panic("boom") })

	tests := []struct {
		name, method, path, body string
		status                   int
	}{
		{"health", http.MethodGet, "/healthz", "", http.StatusOK},
		{"valid JSON", http.MethodPost, "/echo", `{"a":1}`, http.StatusOK},
		{"unknown route", http.MethodGet, "/nope", "", http.StatusNotFound},
		{"wrong method", http.MethodDelete, "/healthz", "", http.StatusMethodNotAllowed},
		{"broken JSON", http.MethodPost, "/echo", `{"a":`, http.StatusBadRequest},
		{"empty body", http.MethodPost, "/echo", "", http.StatusBadRequest},
		{"body that is not UTF-8", http.MethodPost, "/echo", "{\"a\":\"\xff\"}", http.StatusBadRequest},
		{"trailing slash", http.MethodPost, "/echo/", `{"a":1}`, http.StatusNotFound},
		{"body over the limit", http.MethodPost, "/echo", `{"a":"` + strings.Repeat("x", 64) + `"}`, http.StatusRequestEntityTooLarge},
		{"panic", http.MethodGet, "/panic", "", http.StatusInternalServerError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body)))

			if rec.Code != tt.status {
				t.Fatalf("status = %d, want %d (body %s)", rec.Code, tt.status, rec.Body)
			}
			if rec.Header().Get("X-Request-Id") == "" {
				t.Error("no X-Request-Id header")
			}
			if tt.status < 300 {
				return
			}
			var body struct {
				Error string `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Error == "" {
				t.Errorf(`body = %s, want {"error": "..."}`, rec.Body)
			}
		})
	}

	if !strings.Contains(logs.String(), "boom") {
		t.Error("the panic was not logged")
	}
}

// An id reaches the handler decoded as one path segment, whatever it holds.
func TestPathParams(t *testing.T) {
	r := NewRouter(slog.New(slog.DiscardHandler))
	r.GET("/users/:user_id/rules", func(c *gin.Context) {
		c.String(http.StatusOK, c.Param("user_id"))
	})

	tests := []struct {
		path, userID string
		status       int
	}{
		{"/users/alice/rules", "alice", http.StatusOK},
		{"/users/a%2Fb/rules", "a/b", http.StatusOK},
		{"/users/a+b%2Fc/rules", "a+b/c", http.StatusOK},
		{"/users/a%2Bb%20c/rules", "a+b c", http.StatusOK},
		{"/users/50%25/rules", "50%", http.StatusOK},
		{"/users/a%00b/rules", "", http.StatusBadRequest},
		{"/users/%FF/rules", "", http.StatusBadRequest},
	}
	for _, tt := range tests {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tt.path, nil))

		if rec.Code != tt.status {
			t.Errorf("%s: status = %d, want %d (body %s)", tt.path, rec.Code, tt.status, rec.Body)
			continue
		}
		if tt.status == http.StatusOK && rec.Body.String() != tt.userID {
			t.Errorf("%s: user id = %q, want %q", tt.path, rec.Body, tt.userID)
		}
		if tt.status != http.StatusOK && !strings.Contains(rec.Body.String(), `"error"`) {
			t.Errorf(`%s: body = %s, want {"error": "..."}`, tt.path, rec.Body)
		}
	}
}

func TestServeStopsWhenContextIsDone(t *testing.T) {
	// Take a free port from the system, then hand it to Serve.
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := probe.Addr().String()
	if err := probe.Close(); err != nil {
		t.Fatal(err)
	}

	logger := slog.New(slog.DiscardHandler)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, logger, addr, NewRouter(logger)) }()

	status := 0
	for range 100 {
		resp, err := http.Get("http://" + addr + "/healthz")
		if err == nil {
			status = resp.StatusCode
			if err := resp.Body.Close(); err != nil {
				t.Fatal(err)
			}
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if status != http.StatusOK {
		t.Fatalf("GET /healthz status = %d, want 200", status)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve returned %v, want nil after a clean shutdown", err)
		}
	case <-time.After(shutdownGrace):
		t.Fatal("Serve did not return after its context was cancelled")
	}
}
