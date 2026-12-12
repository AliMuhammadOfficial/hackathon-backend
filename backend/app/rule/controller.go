package rule

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"alertengine/app/platform/httpx"
)

// Controller is the HTTP face of the rules API.
type Controller struct {
	service *Service
}

// NewController returns the rules API on top of s.
func NewController(s *Service) *Controller { return &Controller{service: s} }

// Register adds the rules routes to r.
func (c *Controller) Register(r gin.IRouter) {
	r.POST("/users/:user_id/rules", c.create)
	r.GET("/users/:user_id/rules", c.list)
	r.DELETE("/users/:user_id/rules/:rule_id", c.delete)
}

// ruleResponse is a rule as the API returns it: only what its owner posted.
type ruleResponse struct {
	RuleID    string          `json:"rule_id"`
	Name      string          `json:"name"`
	Symbols   []string        `json:"symbols"`
	Condition json.RawMessage `json:"condition"`
}

func (c *Controller) create(ctx *gin.Context) {
	var body json.RawMessage
	if !httpx.DecodeJSON(ctx, httpx.DefaultBodyLimit, &body) {
		return
	}
	r, err := c.service.Create(ctx.Request.Context(), ctx.Param("user_id"), body)
	if err != nil {
		var invalid *ValidationError
		if errors.As(err, &invalid) {
			httpx.Error(ctx, http.StatusBadRequest, invalid.Message)
			return
		}
		httpx.InternalError(ctx, err)
		return
	}
	ctx.JSON(http.StatusCreated, gin.H{"rule_id": r.ID})
}

func (c *Controller) list(ctx *gin.Context) {
	rules, err := c.service.List(ctx.Request.Context(), ctx.Param("user_id"))
	if err != nil {
		httpx.InternalError(ctx, err)
		return
	}
	out := make([]ruleResponse, 0, len(rules)) // never null in the JSON
	for _, r := range rules {
		out = append(out, ruleResponse{RuleID: r.ID, Name: r.Name, Symbols: r.Symbols, Condition: r.Condition})
	}
	ctx.JSON(http.StatusOK, gin.H{"rules": out})
}

func (c *Controller) delete(ctx *gin.Context) {
	err := c.service.Delete(ctx.Request.Context(), ctx.Param("user_id"), ctx.Param("rule_id"))
	if errors.Is(err, ErrNotFound) {
		httpx.Error(ctx, http.StatusNotFound, "rule not found")
		return
	}
	if err != nil {
		httpx.InternalError(ctx, err)
		return
	}
	ctx.Status(http.StatusNoContent)
}
