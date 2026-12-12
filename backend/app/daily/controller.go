package daily

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"alertengine/app/platform/httpx"
	"alertengine/app/rule"
)

const (
	defaultDays    = 30
	maxDays        = 1000
	defaultCandles = 30
)

// Controller serves the backtest endpoint.
type Controller struct {
	service *Service
	getRule func(ctx context.Context, userID, ruleID string) (*rule.Rule, error)
}

// NewController returns the controller. getRule must return rule.ErrNotFound
// for a rule the user does not have; the rules package owns that lookup, and
// passing it in keeps this package from depending on rule storage.
func NewController(s *Service, getRule func(ctx context.Context, userID, ruleID string) (*rule.Rule, error)) *Controller {
	return &Controller{service: s, getRule: getRule}
}

// Register adds GET /users/:user_id/rules/:rule_id/backtest?days=30.
func (c *Controller) Register(r gin.IRouter) {
	r.GET("/users/:user_id/rules/:rule_id/backtest", c.backtest)
	r.GET("/candles", c.candles)
}

// candles serves GET /candles?symbol=&interval=&limit=, the data of a chart.
func (c *Controller) candles(ctx *gin.Context) {
	symbol := strings.TrimSpace(ctx.Query("symbol"))
	if symbol == "" {
		httpx.Error(ctx, http.StatusBadRequest, "symbol is required")
		return
	}
	interval := ctx.DefaultQuery("interval", rule.DailyInterval)
	if !slices.Contains(chartIntervals, interval) {
		httpx.Error(ctx, http.StatusBadRequest, "interval must be one of "+strings.Join(chartIntervals, ", "))
		return
	}
	limit := defaultCandles
	if raw, ok := ctx.GetQuery("limit"); ok {
		var err error
		if limit, err = strconv.Atoi(raw); err != nil || limit < 1 || limit > chartRows {
			httpx.Error(ctx, http.StatusBadRequest, "limit must be an integer from 1 to "+strconv.Itoa(chartRows))
			return
		}
	}

	candles, err := c.service.Candles(ctx.Request.Context(), symbol, interval, limit)
	if err != nil {
		httpx.Error(ctx, http.StatusBadGateway, "market data provider failed: "+err.Error())
		return
	}
	ctx.JSON(http.StatusOK, gin.H{"candles": candles})
}

func (c *Controller) backtest(ctx *gin.Context) {
	r, err := c.getRule(ctx.Request.Context(), ctx.Param("user_id"), ctx.Param("rule_id"))
	if errors.Is(err, rule.ErrNotFound) {
		httpx.Error(ctx, http.StatusNotFound, "rule not found")
		return
	}
	if err != nil {
		httpx.InternalError(ctx, err)
		return
	}

	days := defaultDays
	if raw, ok := ctx.GetQuery("days"); ok {
		days, err = strconv.Atoi(raw)
		if err != nil || days < 1 || days > maxDays {
			httpx.Error(ctx, http.StatusBadRequest, "days must be an integer from 1 to "+strconv.Itoa(maxDays))
			return
		}
	}

	alerts, err := c.service.Backtest(ctx.Request.Context(), r, days)
	switch {
	case errors.Is(err, ErrNotDaily):
		httpx.Error(ctx, http.StatusBadRequest, err.Error())
	case err != nil:
		httpx.Error(ctx, http.StatusBadGateway, "market data provider failed: "+err.Error())
	default:
		ctx.JSON(http.StatusOK, gin.H{"alerts": alerts})
	}
}
