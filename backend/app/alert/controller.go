package alert

import (
	"fmt"
	"math"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"alertengine/app/platform/httpx"
)

// Controller serves the alerts API.
type Controller struct {
	repo *Repository
}

// NewController returns the controller of the alerts in repo.
func NewController(repo *Repository) *Controller {
	return &Controller{repo: repo}
}

// Register adds the alert routes to r.
func (c *Controller) Register(r gin.IRouter) {
	r.GET("/users/:user_id/alerts", c.list)
}

// alertBody is an alert as the API shows it.
type alertBody struct {
	AlertID     string             `json:"alert_id"`
	RuleID      string             `json:"rule_id"`
	Symbol      string             `json:"symbol"`
	TriggeredAt string             `json:"triggered_at"`
	DetectedAt  string             `json:"detected_at"`
	Values      map[string]float64 `json:"values"`
}

func (c *Controller) list(ctx *gin.Context) {
	since, err := parseSince(ctx.Query("since"))
	if err != nil {
		httpx.Error(ctx, http.StatusBadRequest, err.Error())
		return
	}
	alerts, err := c.repo.List(ctx.Request.Context(), ctx.Param("user_id"), since)
	if err != nil {
		httpx.InternalError(ctx, err)
		return
	}
	body := make([]alertBody, len(alerts))
	for i, a := range alerts {
		body[i] = alertBody{
			AlertID:     a.ID,
			RuleID:      a.RuleID,
			Symbol:      a.Symbol,
			TriggeredAt: formatTime(a.TriggeredAt),
			DetectedAt:  formatTime(a.DetectedAt),
			Values:      a.Values,
		}
	}
	ctx.JSON(http.StatusOK, gin.H{"alerts": body})
}

// parseSince reads the since parameter as unix nanoseconds. Without it every
// alert is wanted.
func parseSince(raw string) (int64, error) {
	if raw == "" {
		return math.MinInt64, nil
	}
	// RFC3339Nano also reads a time with no fraction, or with any number of
	// fractional digits up to nine.
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return 0, fmt.Errorf("since: %q is not an RFC 3339 time such as 2026-12-12T15:00:00Z", raw)
	}
	// UnixNano is only defined for the years 1678 to 2262.
	switch year := t.Year(); {
	case year < 1678:
		return math.MinInt64, nil
	case year > 2261:
		return math.MaxInt64, nil
	}
	return t.UnixNano(), nil
}

// formatTime writes unix nanoseconds the one way the API writes an instant.
func formatTime(ns int64) string {
	return time.Unix(0, ns).UTC().Format(httpx.TimeLayout)
}
