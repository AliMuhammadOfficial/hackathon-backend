// Package stats serves GET /stats, the snapshot the UI shows in its header and
// that an operator reads to see the engine's load and memory.
package stats

import (
	"context"
	"net/http"
	"runtime"

	"github.com/gin-gonic/gin"

	"alertengine/app/platform/httpx"
	"alertengine/app/stream"
	"alertengine/app/twelvedata"
)

// Sources are the read functions /stats draws from; serve wires them. The
// package depends on none of the packages that own the numbers, only on their
// shapes, so it needs no database to be tested.
type Sources struct {
	Stream  func() stream.WorkerStats
	Credits func() (limit, used int, history []twelvedata.MinuteUsage)
	Rules   func(ctx context.Context) (int, error)
	Alerts  func(ctx context.Context) (int, error)
}

// Controller serves GET /stats.
type Controller struct {
	sources Sources
}

// NewController returns the controller that reads from s.
func NewController(s Sources) *Controller { return &Controller{sources: s} }

// Register adds GET /stats to r.
func (c *Controller) Register(r gin.IRouter) {
	r.GET("/stats", c.stats)
}

type streamBody struct {
	Connected bool `json:"connected"`
	Symbols   int  `json:"symbols"`
	Waiting   int  `json:"waiting"` // wanted by a rule but without a free subscription slot
}

type minuteBody struct {
	Minute string `json:"minute"`
	Used   int    `json:"used"`
}

type creditsBody struct {
	Limit          int          `json:"limit"`
	UsedThisMinute int          `json:"used_this_minute"`
	PerMinute      []minuteBody `json:"per_minute"`
}

type memoryBody struct {
	HeapBytes  uint64 `json:"heap_bytes"`
	Goroutines int    `json:"goroutines"`
}

type statsBody struct {
	Stream         streamBody  `json:"stream"`
	Credits        creditsBody `json:"credits"`
	TicksPerSecond float64     `json:"ticks_per_second"`
	Rules          int         `json:"rules"`
	Alerts         int         `json:"alerts"`
	Memory         memoryBody  `json:"memory"`
}

func (c *Controller) stats(ctx *gin.Context) {
	rules, err := c.sources.Rules(ctx.Request.Context())
	if err != nil {
		httpx.InternalError(ctx, err)
		return
	}
	alerts, err := c.sources.Alerts(ctx.Request.Context())
	if err != nil {
		httpx.InternalError(ctx, err)
		return
	}

	live := c.sources.Stream()
	limit, used, history := c.sources.Credits()
	perMinute := make([]minuteBody, 0, len(history)) // never null in the JSON
	for _, u := range history {
		perMinute = append(perMinute, minuteBody{Minute: u.Minute.UTC().Format(httpx.TimeLayout), Used: u.Used})
	}

	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)

	ctx.JSON(http.StatusOK, statsBody{
		Stream:         streamBody{Connected: live.Connected, Symbols: live.Symbols, Waiting: live.Waiting},
		Credits:        creditsBody{Limit: limit, UsedThisMinute: used, PerMinute: perMinute},
		TicksPerSecond: live.TicksPerSecond,
		Rules:          rules,
		Alerts:         alerts,
		Memory:         memoryBody{HeapBytes: mem.HeapAlloc, Goroutines: runtime.NumGoroutine()},
	})
}
